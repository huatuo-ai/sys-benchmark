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

package curl

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"github.com/huatuo-ai/sys-benchmark/internal/execution"
)

// Scrape validates that the configured curl invocation produced a nonempty body.
func Scrape(ctx context.Context, argv []string) error {
	counter := &byteCount{}
	var stderr bytes.Buffer
	_, err := execution.Run(ctx, argv, counter, &stderr)
	if err != nil {
		return fmt.Errorf("scrape: %w: %s", err, stderr.String())
	}
	if counter.bytes == 0 {
		return fmt.Errorf("empty scrape response")
	}
	return nil
}

type byteCount struct{ bytes int64 }

func (c *byteCount) Write(p []byte) (int, error) {
	n, err := io.Discard.Write(p)
	c.bytes += int64(n)
	return n, err
}
