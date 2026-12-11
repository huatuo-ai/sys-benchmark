// Copyright 2026 The HuaTuo Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package etcd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/workloads/driver"
	"github.com/huatuo-ai/sys-benchmark/workloads/execution"

	clientv3 "go.etcd.io/etcd/client/v3"
)

type Evaluation struct {
	*execution.Evaluation
}

func (e *Evaluation) Prepare(ctx context.Context) ([]host.Process, error) {
	if err := e.StartServers(ctx); err != nil {
		return nil, err
	}
	processes, err := e.Business(ctx, "etcd", "/usr/local/bin/etcd")
	if err != nil {
		return nil, err
	}
	endpoint := "http://" + e.Variables["server_host"] + ":2379"
	h := driver.NewHTTP()
	defer h.Client.CloseIdleConnections()
	if err = h.Ready(ctx, endpoint+"/health"); err != nil {
		return nil, err
	}
	client, err := clientv3.New(clientv3.Config{
		Endpoints:   []string{endpoint},
		DialTimeout: 10 * time.Second,
		Context:     ctx,
	})
	if err != nil {
		return nil, err
	}
	defer client.Close()
	keys, size, err := driver.Dataset(e.Client.Args)
	if err != nil {
		return nil, err
	}
	for first := 0; first < keys; first += 64 {
		var operations []clientv3.Op
		for i := first; i < min(first+64, keys); i++ {
			operations = append(operations, clientv3.OpPut(fmt.Sprintf("benchmark/%08d", i), strings.Repeat("x", size)))
		}
		request, cancel := context.WithTimeout(ctx, 15*time.Second)
		_, err = client.Txn(request).Then(operations...).Commit()
		cancel()
		if err != nil {
			return nil, err
		}
	}
	request, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	response, err := client.Get(request, "benchmark/", clientv3.WithPrefix(), clientv3.WithCountOnly())
	if err != nil {
		return nil, err
	}
	if response.Count != int64(keys) {
		return nil, fmt.Errorf("etcd prepared %d keys, expected %d", response.Count, keys)
	}
	if err = result.Save(e.Raw+"/dataset.json", map[string]int{"keys": keys, "value_bytes": size}); err != nil {
		return nil, err
	}
	return processes, nil
}

// Load uses the official v3 gRPC client and linearizable reads. Writes are an
// explicit separate experiment and retain the same key/value space.
func Load(ctx context.Context, endpoint, operation string, duration time.Duration, concurrency, keys, size int) (result.Measurement, error) {
	if operation != "get" && operation != "put" {
		return result.Measurement{}, fmt.Errorf("etcd operation must be get or put")
	}
	client, err := clientv3.New(clientv3.Config{
		Endpoints:   []string{endpoint},
		DialTimeout: 10 * time.Second,
		Context:     ctx,
	})
	if err != nil {
		return result.Measurement{}, err
	}
	defer client.Close()
	value := strings.Repeat("x", size)
	return driver.Concurrent(ctx, duration, concurrency, func(ctx context.Context, _ int, sequence uint64) error {
		request, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		key := fmt.Sprintf("benchmark/%08d", sequence%uint64(keys))
		if operation == "put" {
			_, err := client.Put(request, key, value)
			return err
		}
		response, err := client.Get(request, key)
		if err != nil {
			return err
		}
		if len(response.Kvs) != 1 || string(response.Kvs[0].Key) != key || string(response.Kvs[0].Value) != value {
			return fmt.Errorf("etcd returned a missing or corrupt key %s", key)
		}
		return nil
	})
}
