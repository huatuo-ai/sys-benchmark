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
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
)

type Database struct {
	Address        string
	Prefix         string
	First          int
	Last           int
	Size           int
	Authentication string
}

func Describe(args []string, address string) (Database, error) {
	d := Database{
		Address: address,
		First:   1,
		Last:    10000,
		Size:    64,
	}
	for option, field := range map[string]*int{"--key-minimum": &d.First, "--key-maximum": &d.Last, "--data-size": &d.Size} {
		if value, ok := config.Option(args, option); ok {
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 {
				return d, fmt.Errorf("invalid memtier %s", option)
			}
			*field = n
		}
	}
	d.Prefix, _ = config.Option(args, "--key-prefix")
	d.Authentication, _ = config.Option(args, "--authenticate")
	if d.Prefix == "" || d.Last < d.First || d.Last-d.First >= 10000000 || d.Size > 64<<20 {
		return d, fmt.Errorf("Redis initialization requires a prefix, bounded key range and value size")
	}
	for _, option := range []string{"--command", "--data-size-range", "--data-size-list", "--cluster-mode", "--uri", "--unix-socket"} {
		if _, ok := config.Option(args, option); ok {
			return d, fmt.Errorf("managed Redis initialization does not support %s", option)
		}
	}
	return d, nil
}

func writeRequest(out *bufio.Writer, args ...string) error {
	if _, err := fmt.Fprintf(out, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, arg := range args {
		if _, err := fmt.Fprintf(out, "$%d\r\n%s\r\n", len(arg), arg); err != nil {
			return err
		}
	}
	return nil
}

func readReply(in *bufio.Reader) (string, error) {
	line, err := in.ReadString('\n')
	if err != nil {
		return "", err
	}
	if len(line) < 3 || !strings.HasSuffix(line, "\r\n") {
		return "", fmt.Errorf("invalid Redis reply")
	}
	if line[0] == '-' {
		return "", fmt.Errorf("Redis: %s", strings.TrimSpace(line[1:]))
	}
	if line[0] == '$' {
		n, err := strconv.Atoi(strings.TrimSpace(line[1:]))
		if err != nil || n < 0 || n > 64<<20 {
			return "", fmt.Errorf("invalid Redis bulk reply")
		}
		data := make([]byte, n+2)
		_, err = io.ReadFull(in, data)
		return string(data[:n]), err
	}
	if line[0] != '+' && line[0] != ':' {
		return "", fmt.Errorf("unsupported Redis reply")
	}
	return strings.TrimSuffix(line[1:], "\r\n"), nil
}

func (d Database) connect(ctx context.Context) (net.Conn, *bufio.Reader, *bufio.Writer, error) {
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", d.Address)
	if err != nil {
		return nil, nil, nil, err
	}
	deadline := time.Now().Add(30 * time.Second)
	if t, ok := ctx.Deadline(); ok && t.Before(deadline) {
		deadline = t
	}
	if err = conn.SetDeadline(deadline); err != nil {
		conn.Close()
		return nil, nil, nil, err
	}
	in, out := bufio.NewReader(conn), bufio.NewWriter(conn)
	if d.Authentication != "" {
		args := []string{"AUTH", d.Authentication}
		if user, password, ok := strings.Cut(d.Authentication, ":"); ok {
			args = []string{"AUTH", user, password}
		}
		if err = writeRequest(out, args...); err == nil {
			err = out.Flush()
		}
		if err == nil {
			_, err = readReply(in)
		}
		if err != nil {
			conn.Close()
			return nil, nil, nil, err
		}
	}
	return conn, in, out, nil
}

func (d Database) Ready(ctx context.Context) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var last error
	for {
		conn, in, out, err := d.connect(ctx)
		if err == nil {
			err = writeRequest(out, "PING")
			if err == nil {
				err = out.Flush()
			}
			var reply string
			if err == nil {
				reply, err = readReply(in)
			}
			conn.Close()
			if err == nil && reply == "PONG" {
				return nil
			}
		}
		last = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("Redis readiness: %w (%v)", ctx.Err(), last)
		case <-ticker.C:
		}
	}
}

func (d Database) Prepare(ctx context.Context) error {
	conn, in, out, err := d.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	value := strings.Repeat("x", d.Size)
	for first := d.First; first <= d.Last; first += 500 {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
			return err
		}
		last := min(d.Last, first+499)
		for n := first; n <= last; n++ {
			if err = writeRequest(out, "SET", d.Prefix+strconv.Itoa(n), value); err != nil {
				return err
			}
		}
		if err = out.Flush(); err != nil {
			return err
		}
		for n := first; n <= last; n++ {
			reply, err := readReply(in)
			if err != nil {
				return err
			}
			if reply != "OK" {
				return fmt.Errorf("Redis SET returned %q", reply)
			}
		}
	}
	return nil
}

func (d Database) Clear(ctx context.Context) error {
	conn, in, out, err := d.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	for first := d.First; first <= d.Last; first += 500 {
		args := []string{"UNLINK"}
		for n := first; n <= min(d.Last, first+499); n++ {
			args = append(args, d.Prefix+strconv.Itoa(n))
		}
		if err = writeRequest(out, args...); err != nil {
			return err
		}
		if err = out.Flush(); err != nil {
			return err
		}
		if _, err = readReply(in); err != nil {
			return err
		}
	}
	return nil
}
