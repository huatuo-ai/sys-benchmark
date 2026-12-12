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

package iotracing

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVerifyWorkloadInode(t *testing.T) {
	dir := t.TempDir()
	snapshot := `{"process_file_io_stats":[{"total_files":[
		{"major":8,"minor":1,"inode":12,"fs_read_bps":1024},
		{"major":8,"minor":2,"inode":13,"fs_write_bps":512},
		{"major":8,"minor":1,"inode":14,"disk_read_bps":512}
	]}]}`
	if err := os.WriteFile(filepath.Join(dir, "iotracing.json"), []byte(snapshot), 0600); err != nil {
		t.Fatal(err)
	}

	if _, err := Verify(dir, "8:1", []uint64{13, 14}); err == nil {
		t.Fatal("accepted I/O from another file, device or layer")
	}
	inode, err := Verify(dir, "8:1", []uint64{11, 12})
	if err != nil || inode != 12 {
		t.Fatalf("expected file 12 on 8:1, got %d, %v", inode, err)
	}
}
