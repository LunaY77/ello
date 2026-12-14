//go:build !windows || mockey_disable_ss

package parity_test

import (
	"testing"

	"github.com/bytedance/mockey"
	"github.com/smartystreets/goconvey/convey"
)

//go:noinline
func runtimeLabel() string {
	return "live"
}

// TestPoC1MockeyPatchConvey verifies ByteDance mockey + goconvey PatchConvey
// scoping. On Windows with Go 1.25+, invoke with `-tags mockey_disable_ss -gcflags="all=-N -l"`.
func TestPoC1MockeyPatchConvey(t *testing.T) {
	mockey.PatchConvey("mockey patches and restores non-inlined seam", t, func() {
		mockey.Mock(runtimeLabel).Return("mocked").Build()
		convey.So(runtimeLabel(), convey.ShouldEqual, "mocked")
	})
	if got := runtimeLabel(); got != "live" {
		t.Fatalf("expected mockey unpatch to restore 'live', got %q", got)
	}
}
