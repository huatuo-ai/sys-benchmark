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

package elasticsearch

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/host"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
	"github.com/huatuo-ai/sys-benchmark/workloads/driver"
	"github.com/huatuo-ai/sys-benchmark/workloads/execution"
)

type Evaluation struct {
	*execution.Evaluation
}

func (e *Evaluation) Prepare(ctx context.Context) ([]host.Process, error) {
	if err := e.StartServers(ctx); err != nil {
		return nil, err
	}
	processes, err := e.Business(ctx, "elasticsearch", "org.elasticsearch.bootstrap.Elasticsearch")
	if err != nil {
		return nil, err
	}
	url := "http://" + e.Variables["server_host"] + ":9200"
	h := driver.NewHTTP()
	defer h.Client.CloseIdleConnections()
	if err = h.Ready(ctx, url+"/_cluster/health?wait_for_status=yellow&timeout=1s"); err != nil {
		return nil, err
	}
	keys, size, err := driver.Dataset(e.Client.Args)
	if err != nil {
		return nil, err
	}
	const mapping = `{"settings":{"number_of_shards":1,"number_of_replicas":0},"mappings":{"properties":{"bucket":{"type":"integer"},"score":{"type":"long"},"payload":{"type":"text"}}}}`
	if err = h.JSON(ctx, http.MethodPut, url+"/benchmark", mapping, nil); err != nil {
		return nil, err
	}
	for first := 0; first < keys; first += 500 {
		var body strings.Builder
		for i := first; i < min(first+500, keys); i++ {
			fmt.Fprintf(&body, "{\"index\":{\"_id\":\"%d\"}}\n{\"bucket\":%d,\"score\":%d,\"payload\":\"%s\"}\n", i, i%128, i%1000, strings.Repeat("x", size))
		}
		var bulk struct {
			Errors bool `json:"errors"`
		}
		if err = h.JSON(ctx, http.MethodPost, url+"/benchmark/_bulk", body.String(), &bulk); err != nil {
			return nil, err
		}
		if bulk.Errors {
			return nil, fmt.Errorf("Elasticsearch bulk preparation contained item errors")
		}
	}
	if err = h.JSON(ctx, http.MethodPost, url+"/benchmark/_refresh", "", nil); err != nil {
		return nil, err
	}
	var count struct {
		Count int `json:"count"`
	}
	if err = h.JSON(ctx, http.MethodGet, url+"/benchmark/_count", "", &count); err != nil {
		return nil, err
	}
	if count.Count != keys {
		return nil, fmt.Errorf("Elasticsearch prepared %d documents, expected %d", count.Count, keys)
	}
	if err = result.Save(e.Raw+"/dataset.json", map[string]int{"documents": keys, "payload_bytes": size}); err != nil {
		return nil, err
	}
	return processes, nil
}

// Load varies a deterministic range predicate to prevent request-cache hits.
// Every search verifies all shards and the aggregation count before contributing.
func Load(ctx context.Context, url string, duration time.Duration, concurrency, keys int) (result.Measurement, error) {
	h := driver.NewHTTP()
	defer h.Client.CloseIdleConnections()
	return driver.Concurrent(ctx, duration, concurrency, func(ctx context.Context, _ int, sequence uint64) error {
		minimum := int(sequence % 900)
		body := fmt.Sprintf(`{"size":0,"track_total_hits":true,"query":{"range":{"score":{"gte":%d}}},"aggs":{"buckets":{"terms":{"field":"bucket","size":128},"aggs":{"total":{"sum":{"field":"score"}}}}}}`, minimum)
		var search struct {
			TimedOut bool `json:"timed_out"`
			Shards   struct {
				Failed int `json:"failed"`
			} `json:"_shards"`
			Hits struct {
				Total struct {
					Value int `json:"value"`
				} `json:"total"`
			} `json:"hits"`
			Aggregations struct {
				Buckets struct {
					Items []struct {
						Count int `json:"doc_count"`
					} `json:"buckets"`
				} `json:"buckets"`
			} `json:"aggregations"`
		}
		if err := h.JSON(ctx, http.MethodPost, url+"/benchmark/_search?request_cache=false", body, &search); err != nil {
			return err
		}
		expected := (keys/1000)*(1000-minimum) + max(keys%1000-minimum, 0)
		count := 0
		for _, bucket := range search.Aggregations.Buckets.Items {
			count += bucket.Count
		}
		if search.TimedOut || search.Shards.Failed != 0 || search.Hits.Total.Value != expected || count != expected {
			return fmt.Errorf("search result failed validation: hits=%d, aggregated=%d, expected=%d", search.Hits.Total.Value, count, expected)
		}
		return nil
	})
}
