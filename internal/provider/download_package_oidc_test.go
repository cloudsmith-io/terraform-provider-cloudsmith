// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

//nolint:testpackage
package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cloudsmithpackage "github.com/cloudsmith-io/terraform-provider-cloudsmith/internal/schema/pkg"
)

func TestDownloadPackageUsesOIDCExchangeToken(t *testing.T) {
	t.Parallel()

	const (
		assertion      = "tfc-workload-identity-token"
		exchangedToken = "cloudsmith-oidc-token"
		packageBody    = "package contents"
	)

	var exchanges atomic.Int32
	authorization := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/openid/test-org/":
			exchanges.Add(1)
			var payload struct {
				OIDCToken   string `json:"oidc_token"`
				ServiceSlug string `json:"service_slug"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if payload.OIDCToken != assertion || payload.ServiceSlug != "terraform-cloud" {
				http.Error(w, "unexpected exchange payload", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"token":%q}`, exchangedToken)
		case r.Method == http.MethodGet && (strings.TrimSuffix(r.URL.Path, "/") == "/user/self" || strings.TrimSuffix(r.URL.Path, "/") == "/v1/user/self"):
			if r.Header.Get("X-Api-Key") != exchangedToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"email":"sa@example.com","name":"tfc","slug":"tfc","slug_perm":"tfc"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/package.tar.gz":
			authorization <- r.Header.Get("Authorization")
			fmt.Fprint(w, packageBody)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	tokens := &oidcTokenSource{
		identity: oidcIdentity{organization: "test-org", serviceSlug: "terraform-cloud"},
		apiHost:  server.URL,
		getenv: func(key string) string {
			if key == "TFC_WORKLOAD_IDENTITY_TOKEN" {
				return assertion
			}
			return ""
		},
		now: time.Now,
	}
	config, diags := newProviderConfig(context.Background(), server.URL, tokens, nil, "test-agent")
	if diags.HasError() {
		t.Fatalf("configure provider: %v", diags)
	}

	downloaded, err := cloudsmithpackage.DownloadPackage(server.URL+"/package.tar.gz", t.TempDir(), config, false)
	if err != nil {
		t.Fatalf("download package: %v", err)
	}
	if got := <-authorization; got != "Token "+exchangedToken {
		t.Fatalf("Authorization = %q, want %q", got, "Token "+exchangedToken)
	}
	if got := exchanges.Load(); got != 1 {
		t.Fatalf("OIDC exchanges = %d, want 1", got)
	}
	contents, err := os.ReadFile(downloaded)
	if err != nil {
		t.Fatalf("read downloaded package: %v", err)
	}
	if got := string(contents); got != packageBody {
		t.Fatalf("downloaded contents = %q, want %q", got, packageBody)
	}
}

// downloadTestJWT builds an unsigned JWT with the given subject and a far
// future exp, so the token source caches it and only a 401 replaces it.
func downloadTestJWT(subject string) string {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	return enc(`{"alg":"none"}`) + "." + enc(fmt.Sprintf(`{"sub":%q,"exp":4102444800}`, subject)) + ".sig"
}

// newDownloadTestServers starts an API server that exchanges OIDC assertions
// for JWTs and accepts them on /user/self, plus a separate download server, as
// dl.cloudsmith.io or a custom download domain is a different host from
// api_host. download handles every request to the download server.
func newDownloadTestServers(t *testing.T, tokens []string, download http.HandlerFunc) (api, dl *httptest.Server, exchanges *atomic.Int32) {
	t.Helper()
	exchanges = &atomic.Int32{}
	api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/openid/test-org/":
			n := int(exchanges.Add(1)) - 1
			if n >= len(tokens) {
				n = len(tokens) - 1
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"token":%q}`, tokens[n])
		case r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/user/self":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"email":"sa@example.com","name":"tfc","slug":"tfc","slug_perm":"tfc"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(api.Close)
	dl = httptest.NewServer(download)
	t.Cleanup(dl.Close)
	return api, dl, exchanges
}

func newDownloadTestConfig(t *testing.T, apiURL string) *oidcTokenSource {
	t.Helper()
	return &oidcTokenSource{
		identity: oidcIdentity{organization: "test-org", serviceSlug: "terraform-cloud"},
		apiHost:  apiURL,
		getenv: func(key string) string {
			if key == "TFC_WORKLOAD_IDENTITY_TOKEN" {
				return "tfc-workload-identity-token"
			}
			return ""
		},
		now: time.Now,
	}
}

// Regression test for #321: an OIDC-issued JWT must reach the download domain
// as a Bearer token. The download service returns 401 for a JWT sent as Token.
func TestDownloadPackageSendsJWTAsBearerToDownloadDomain(t *testing.T) {
	t.Parallel()

	jwt := downloadTestJWT("first")
	var authorization atomic.Value
	api, dl, _ := newDownloadTestServers(t, []string{jwt}, func(w http.ResponseWriter, r *http.Request) {
		authorization.Store(r.Header.Get("Authorization"))
		if r.Header.Get("X-Api-Key") != "" {
			t.Errorf("download request carried X-Api-Key")
		}
		if r.Header.Get("Authorization") != "Bearer "+jwt {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, "package contents")
	})

	config, diags := newProviderConfig(context.Background(), api.URL, newDownloadTestConfig(t, api.URL), nil, "test-agent")
	if diags.HasError() {
		t.Fatalf("configure provider: %v", diags)
	}
	if _, err := cloudsmithpackage.DownloadPackage(dl.URL+"/org/repo/raw/files/package.zip", t.TempDir(), config, false); err != nil {
		t.Fatalf("download package: %v", err)
	}
	if got, want := authorization.Load(), "Bearer "+jwt; got != want {
		t.Fatalf("Authorization = %q, want %q", got, want)
	}
}

func TestDownloadPackageSendsAPIKeyAsToken(t *testing.T) {
	t.Parallel()

	const apiKey = "0123456789abcdef0123456789abcdef"
	var authorization atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.TrimSuffix(r.URL.Path, "/") == "/user/self":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"email":"u@example.com","name":"u","slug":"u","slug_perm":"u"}`)
		default:
			authorization.Store(r.Header.Get("Authorization"))
			fmt.Fprint(w, "package contents")
		}
	}))
	t.Cleanup(server.Close)
	dl := httptest.NewServer(server.Config.Handler)
	t.Cleanup(dl.Close)

	config, diags := NewStaticTokenProviderConfig(context.Background(), server.URL, apiKey, nil, "test-agent")
	if diags.HasError() {
		t.Fatalf("configure provider: %v", diags)
	}
	if _, err := cloudsmithpackage.DownloadPackage(dl.URL+"/package.tar.gz", t.TempDir(), config, false); err != nil {
		t.Fatalf("download package: %v", err)
	}
	if got, want := authorization.Load(), "Token "+apiKey; got != want {
		t.Fatalf("Authorization = %q, want %q", got, want)
	}
}

// The download domain is not api_host, so apiKeyTransport's 401 retry does not
// run there. DownloadPackage must discard a rejected OIDC token and retry once.
func TestDownloadPackageRefreshesRejectedOIDCToken(t *testing.T) {
	t.Parallel()

	stale, fresh := downloadTestJWT("stale"), downloadTestJWT("fresh")
	var seen []string
	var mu sync.Mutex
	api, dl, exchanges := newDownloadTestServers(t, []string{stale, fresh}, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+fresh {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, "package contents")
	})

	config, diags := newProviderConfig(context.Background(), api.URL, newDownloadTestConfig(t, api.URL), nil, "test-agent")
	if diags.HasError() {
		t.Fatalf("configure provider: %v", diags)
	}
	if _, err := cloudsmithpackage.DownloadPackage(dl.URL+"/package.zip", t.TempDir(), config, false); err != nil {
		t.Fatalf("download package: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got, want := strings.Join(seen, ","), "Bearer "+stale+",Bearer "+fresh; got != want {
		t.Fatalf("download credentials = %q, want %q", got, want)
	}
	if got := exchanges.Load(); got != 2 {
		t.Fatalf("OIDC exchanges = %d, want 2", got)
	}
}

// A static API key cannot be refreshed, so a 401 is returned without a retry.
func TestDownloadPackageDoesNotRetryStaticKey(t *testing.T) {
	t.Parallel()

	var downloads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSuffix(r.URL.Path, "/") == "/user/self" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"email":"u@example.com","name":"u","slug":"u","slug_perm":"u"}`)
			return
		}
		downloads.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	dl := httptest.NewServer(server.Config.Handler)
	t.Cleanup(dl.Close)

	config, diags := NewStaticTokenProviderConfig(context.Background(), server.URL, "static-key", nil, "test-agent")
	if diags.HasError() {
		t.Fatalf("configure provider: %v", diags)
	}
	if _, err := cloudsmithpackage.DownloadPackage(dl.URL+"/package.zip", t.TempDir(), config, false); err == nil {
		t.Fatal("download package: want error on 401")
	}
	if got := downloads.Load(); got != 1 {
		t.Fatalf("download attempts = %d, want 1", got)
	}
}

// The download domain redirects to object storage. The credential must not
// follow the redirect to another host.
func TestDownloadPackageDoesNotForwardCredentialOnRedirect(t *testing.T) {
	t.Parallel()

	jwt := downloadTestJWT("first")
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("storage request Authorization = %q, want empty", got)
		}
		if got := r.Header.Get("X-Api-Key"); got != "" {
			t.Errorf("storage request X-Api-Key = %q, want empty", got)
		}
		fmt.Fprint(w, "package contents")
	}))
	t.Cleanup(storage.Close)
	// httptest servers share 127.0.0.1, and Go only strips Authorization on a
	// redirect to a different host name, so send the redirect to "localhost".
	storageURL := strings.Replace(storage.URL, "127.0.0.1", "localhost", 1)

	api, dl, _ := newDownloadTestServers(t, []string{jwt}, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, storageURL+"/signed/package.zip", http.StatusFound)
	})

	config, diags := newProviderConfig(context.Background(), api.URL, newDownloadTestConfig(t, api.URL), nil, "test-agent")
	if diags.HasError() {
		t.Fatalf("configure provider: %v", diags)
	}
	if _, err := cloudsmithpackage.DownloadPackage(dl.URL+"/package.zip", t.TempDir(), config, false); err != nil {
		t.Fatalf("download package: %v", err)
	}
}
