//go:build !embedweb

package web

import "testing"

func TestAssetsDisabledWithoutBuildTag(t *testing.T) {
	if assets := Assets(); assets != nil {
		t.Fatalf("Assets() = %v, want nil without embedweb tag", assets)
	}
}
