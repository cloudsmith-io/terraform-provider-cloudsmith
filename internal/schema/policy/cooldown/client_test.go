// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

package cooldown

import (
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

func TestMergeDiagsSkipsDuplicates(t *testing.T) {
	t.Parallel()
	put := warningDiags([]guideWarning{
		{Field: "exempt_package_prefixes", Format: "npm", Value: "@", Code: "shortPrefix", Message: "Prefix is very short."},
		{Field: "actions", Value: "act", Code: "setStateActionNotHidden", Message: "Not hidden."},
	})
	read := warningDiags([]guideWarning{
		{Field: "actions", Value: "act", Code: "setStateActionNotHidden", Message: "Not hidden."},
	})
	if got := mergeDiags(put, read); len(got) != 2 {
		t.Fatalf("mergeDiags = %#v, want the two distinct warnings", got)
	}
}
