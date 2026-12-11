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

package nats

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/workloads/driver"
	"github.com/huatuo-ai/sys-benchmark/workloads/execution"

	natsclient "github.com/nats-io/nats.go"
)

type Evaluation struct {
	*execution.Evaluation
}

func (e *Evaluation) Prepare(ctx context.Context) ([]host.Process, error) {
	if err := e.StartServers(ctx); err != nil {
		return nil, err
	}
	processes, err := e.Business(ctx, "nats", "nats-server")
	if err != nil {
		return nil, err
	}
	ready, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ready, "tcp", e.Variables["server_host"]+":4222")
		if err == nil {
			conn.Close()
			break
		}
		select {
		case <-ready.Done():
			return nil, fmt.Errorf("NATS readiness: %w", ready.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	return processes, nil
}

// Load is Core NATS publish/subscribe with one outstanding message per worker.
// Throughput counts deliveries, and P99 covers publish through verified receipt.
// No reconnect/retry may hide message loss or change the server under observation.
func Load(ctx context.Context, url string, duration time.Duration, concurrency, size int) (result.Measurement, error) {
	if concurrency < 1 || concurrency > 1024 || size < 16 || size > 65536 {
		return result.Measurement{}, fmt.Errorf("invalid NATS concurrency or payload size")
	}
	var connections []*natsclient.Conn
	var subscriptions []*natsclient.Subscription
	var payloads [][]byte
	defer func() {
		for _, conn := range connections {
			conn.Close()
		}
	}()
	for i := range concurrency {
		conn, err := natsclient.Connect(url, natsclient.Timeout(5*time.Second), natsclient.NoReconnect())
		if err != nil {
			return result.Measurement{}, err
		}
		connections = append(connections, conn)
		sub, err := conn.SubscribeSync(fmt.Sprintf("benchmark.worker.%d", i))
		if err != nil {
			return result.Measurement{}, err
		}
		if err = conn.FlushTimeout(5 * time.Second); err != nil {
			return result.Measurement{}, err
		}
		subscriptions = append(subscriptions, sub)
		payloads = append(payloads, bytes.Repeat([]byte{'x'}, size))
	}
	return driver.Concurrent(ctx, duration, concurrency, func(ctx context.Context, worker int, sequence uint64) error {
		payload := payloads[worker]
		binary.BigEndian.PutUint64(payload, sequence)
		sub := subscriptions[worker]
		if err := connections[worker].Publish(sub.Subject, payload); err != nil {
			return err
		}
		request, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		message, err := sub.NextMsgWithContext(request)
		if err != nil {
			return err
		}
		if !bytes.Equal(message.Data, payload) {
			return fmt.Errorf("NATS worker %d received a duplicate, reordered or corrupt message", worker)
		}
		return nil
	})
}
