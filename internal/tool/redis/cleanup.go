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

package redis

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/measurement"
)

const maxKey = 10000

// Each memtier job uses the dedicated prefix and the bounded numeric keyspace
// 1..maxKey. UNLINK batches release those keys without scanning the business DB.
func Cleanup(ctx context.Context, m *measurement.Manifest) error {
	prefix := m.Resources["redis_prefix"]
	if prefix == "" {
		return nil
	}
	if !strings.HasPrefix(prefix, m.ID+"-") {
		return fmt.Errorf("unexpected Redis key prefix %q", prefix)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", m.Plan.Environment.RedisAddress)
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err = conn.SetDeadline(deadline); err != nil {
		return err
	}
	out := bufio.NewWriter(conn)
	in := bufio.NewReader(conn)
	for first := 1; first <= maxKey; first += 500 {
		count := min(500, maxKey-first+1)
		fmt.Fprintf(out, "*%d\r\n$6\r\nUNLINK\r\n", count+1)
		for n := first; n < first+count; n++ {
			key := prefix + strconv.Itoa(n)
			fmt.Fprintf(out, "$%d\r\n%s\r\n", len(key), key)
		}
		if err = out.Flush(); err != nil {
			return err
		}
		reply, err := in.ReadString('\n')
		if err != nil {
			return err
		}
		if !strings.HasPrefix(reply, ":") {
			return fmt.Errorf("Redis cleanup: %s", strings.TrimSpace(reply))
		}
	}
	delete(m.Resources, "redis_prefix")
	return nil
}
