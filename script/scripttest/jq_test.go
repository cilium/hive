// Copyright 2026 The Cilium Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package scripttest_test

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/cilium/hive/script"
	"github.com/cilium/hive/script/scripttest"
	"github.com/spf13/pflag"
)

func TestJQCancellation(t *testing.T) {
	for _, name := range []string{"jq", "yq"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			state, err := script.NewState(ctx, t.TempDir(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer state.CloseAndWait(io.Discard)
			if err := os.WriteFile(state.Path("input"), []byte("null\n"), 0600); err != nil {
				t.Fatal(err)
			}

			cmd := scripttest.DefaultCmds()[name]
			state.Flags = pflag.NewFlagSet(name, pflag.ContinueOnError)
			cmd.Usage().Flags(state.Flags)
			// Call the command directly so the engine's context check does not
			// intercept the cancellation before the filter sees it.
			cancel()
			if _, err := cmd.Run(state, ".", "input"); !errors.Is(err, context.Canceled) {
				t.Fatalf("%s returned %v, want context.Canceled", name, err)
			}
		})
	}
}
