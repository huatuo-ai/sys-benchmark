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

package runner

import (
	"context"

	"github.com/huatuo-ai/sys-benchmark/internal/config"
	"github.com/huatuo-ai/sys-benchmark/internal/result"
)

// Scenario binds a versioned pair definition to its workload and resource owner.
type Scenario struct {
	Defaults  config.Plan
	Baseline  string
	Candidate string
	Validate  func(config.Plan) error
	Open      func(*result.Recorder) Session
	Cleanup   func(context.Context, *result.Manifest) error
}

type Session interface {
	Prepare(context.Context) error
	Measure(context.Context, *result.Sample, func(string) error) error
}
