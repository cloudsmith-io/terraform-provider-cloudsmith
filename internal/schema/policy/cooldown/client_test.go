// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

package cooldown

import (
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
)

func TestWarningDiags(t *testing.T) {
	t.Parallel()
	diags := warningDiags([]guideWarning{{
		Field: "exempt_package_prefixes", Format: "npm", Value: "@", Code: "shortPrefix", Message: "Prefix is very short.",
	}})
	if len(diags) != 1 || diags[0].Severity != diag.Warning {
		t.Fatalf("diags = %#v, want one warning", diags)
	}
	if diags[0].Summary != "Prefix is very short." {
		t.Errorf("summary = %q", diags[0].Summary)
	}
	if want := `field: exempt_package_prefixes, format: npm, value: "@" (shortPrefix)`; diags[0].Detail != want {
		t.Errorf("detail = %q, want %q", diags[0].Detail, want)
	}
}

func TestWarningDiagsSummaryFallback(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   guideWarning
		want string
	}{
		{"code when message empty", guideWarning{Field: "included_formats", Code: "someCode"}, "someCode"},
		{"generic when both empty", guideWarning{Field: "included_formats"}, "cooldown policy warning"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			diags := warningDiags([]guideWarning{c.in})
			if len(diags) != 1 || diags[0].Summary != c.want {
				t.Fatalf("summary = %q, want %q", diags[0].Summary, c.want)
			}
		})
	}
}

func TestMergeStrings(t *testing.T) {
	t.Parallel()
	got := mergeStrings([]string{"b", "a"}, []string{"a", "c"})
	if want := []string{"a", "b", "c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("mergeStrings = %v, want %v", got, want)
	}
}
