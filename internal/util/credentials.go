// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

package util

import "strings"

// IsJWT reports whether a credential is a JWT, such as a token from an OIDC
// exchange or a SAML sign-in, rather than an opaque API key.
func IsJWT(token string) bool {
	return strings.HasPrefix(token, "eyJ") && strings.Count(token, ".") == 2
}

// DownloadAuthorization returns the Authorization header value for a package
// download from the Cloudsmith download domain (dl.cloudsmith.io or a custom
// download domain). The download service accepts a JWT only as a Bearer token
// and an API key as Token.
func DownloadAuthorization(token string) string {
	if IsJWT(token) {
		return "Bearer " + token
	}
	return "Token " + token
}

// TokenInvalidator is implemented by token sources that can replace a
// credential the server rejected, such as the OIDC token source. Callers that
// get a 401 outside the API transport use it to discard the rejected token and
// retry once with a fresh one.
type TokenInvalidator interface {
	InvalidateToken(used string)
}
