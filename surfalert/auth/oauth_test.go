package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// memOAuthStore is an in-memory oauthStore.
type memOAuthStore struct {
	mu      sync.Mutex
	clients map[string]oauthClient
	grants  map[string]grant
}

func newMemOAuthStore() *memOAuthStore {
	return &memOAuthStore{clients: map[string]oauthClient{}, grants: map[string]grant{}}
}

func (s *memOAuthStore) addClient(_ context.Context, c oauthClient) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clients[c.ID] = c
	return nil
}

func (s *memOAuthStore) client(_ context.Context, id string) (oauthClient, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.clients[id]
	if !ok {
		return c, errNotFound
	}
	return c, nil
}

func (s *memOAuthStore) addGrant(_ context.Context, g grant) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.grants[g.Hash] = g
	return nil
}

func (s *memOAuthStore) grant(_ context.Context, hash, kind string) (grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.grants[hash]
	if !ok || g.Kind != kind {
		return grant{}, errNotFound
	}
	return g, nil
}

func (s *memOAuthStore) useGrant(_ context.Context, hash, kind string, now time.Time) (grant, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.grants[hash]
	if !ok || g.Kind != kind {
		return grant{}, false, errNotFound
	}
	before := g
	g.UsedAt = now
	s.grants[hash] = g
	return before, !before.UsedAt.IsZero(), nil
}

func (s *memOAuthStore) revokeFamily(_ context.Context, family string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for h, g := range s.grants {
		if g.Family == family {
			delete(s.grants, h)
		}
	}
	return nil
}

var alice = Account{GoogleSub: "google-alice", UserID: "u_alice", Email: "alice@example.com", Name: "Alice"}

const aliceSession = "alice-session-token"

// oauthEnv is surfalert's OAuth server and an MCP server with one tool,
// whoami, which answers with the user the call acts as.
type oauthEnv struct {
	srv       *httptest.Server
	o         *OAuthServer
	store     *memOAuthStore
	clock     time.Duration // added to the real time
	aliceGone bool
}

func newOAuthEnv(t *testing.T) *oauthEnv {
	t.Helper()
	mux := http.NewServeMux()
	// As in surfalert, every route is also served under /api.
	root := http.NewServeMux()
	root.Handle("/api/", http.StripPrefix("/api", mux))
	root.Handle("/", mux)
	e := &oauthEnv{srv: httptest.NewServer(root), store: newMemOAuthStore()}
	t.Cleanup(e.srv.Close)
	e.o = &OAuthServer{
		issuer:   e.srv.URL,
		resource: e.srv.URL + "/api/mcp",
		store:    e.store,
		currentAccount: func(r *http.Request) (Account, error) {
			if c, err := r.Cookie(sessionCookie); err == nil && c.Value == aliceSession {
				return alice, nil
			}
			return Account{}, ErrSignedOut
		},
		accountBySub: func(_ context.Context, sub string) (Account, error) {
			if sub == alice.GoogleSub && !e.aliceGone {
				return alice, nil
			}
			return Account{}, ErrSignedOut
		},
		now: func() time.Time { return time.Now().Add(e.clock) },
	}

	s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	type whoami struct {
		UserID string `json:"user_id"`
	}
	mcp.AddTool(s, &mcp.Tool{Name: "whoami"}, func(_ context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, whoami, error) {
		if req.Extra == nil || req.Extra.TokenInfo == nil {
			return nil, whoami{}, errors.New("no token info")
		}
		return nil, whoami{UserID: req.Extra.TokenInfo.UserID}, nil
	})
	e.o.Routes(mux, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	return e
}

var noRedirects = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

var hiddenField = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// browse plays Alice's browser: it opens the authorization URL signed in,
// presses decision ("allow" or "deny") on the consent page, and returns where
// the browser was sent.
func (e *oauthEnv) browse(authURL, decision string) (*url.URL, error) {
	req, _ := http.NewRequest(http.MethodGet, authURL, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: aliceSession})
	res, err := noRedirects.Do(req)
	if err != nil {
		return nil, err
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("consent page: status %d: %s", res.StatusCode, page)
	}
	form := url.Values{"decision": {decision}}
	for _, m := range hiddenField.FindAllStringSubmatch(string(page), -1) {
		form.Set(m[1], html.UnescapeString(m[2]))
	}
	req, _ = http.NewRequest(http.MethodPost, e.srv.URL+"/api/oauth/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: aliceSession})
	res, err = noRedirects.Do(req)
	if err != nil {
		return nil, err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusFound {
		return nil, fmt.Errorf("consent answer: status %d, want a redirect", res.StatusCode)
	}
	return url.Parse(res.Header.Get("Location"))
}

func (e *oauthEnv) register(t *testing.T, body string) (*http.Response, map[string]any) {
	t.Helper()
	res, err := http.Post(e.srv.URL+"/api/oauth/register", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

const testRedirect = "http://127.0.0.1:7777/callback"

func (e *oauthEnv) registerPublicClient(t *testing.T) string {
	t.Helper()
	res, out := e.register(t, `{"client_name":"Test app","redirect_uris":["`+testRedirect+`"],"token_endpoint_auth_method":"none","grant_types":["authorization_code","refresh_token"]}`)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("register: status %d %v", res.StatusCode, out)
	}
	return out["client_id"].(string)
}

const testVerifier = "verifier-verifier-verifier-verifier-verifier-0123456789"

func challengeFor(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (e *oauthEnv) authorizeURL(clientID string, extra url.Values) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {testRedirect},
		"state":                 {"client-state"},
		"code_challenge":        {challengeFor(testVerifier)},
		"code_challenge_method": {"S256"},
		"resource":              {e.o.resource},
	}
	for k, v := range extra {
		q[k] = v
	}
	return e.srv.URL + "/api/oauth/authorize?" + q.Encode()
}

// approvedCode registers a client and returns a code Alice approved for it.
func (e *oauthEnv) approvedCode(t *testing.T) (clientID, code string) {
	t.Helper()
	clientID = e.registerPublicClient(t)
	back, err := e.browse(e.authorizeURL(clientID, nil), "allow")
	if err != nil {
		t.Fatal(err)
	}
	return clientID, back.Query().Get("code")
}

func (e *oauthEnv) token(t *testing.T, form url.Values) (int, map[string]any) {
	t.Helper()
	res, err := http.PostForm(e.srv.URL+"/api/oauth/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (e *oauthEnv) exchange(t *testing.T, clientID, code, verifier string) (int, map[string]any) {
	return e.token(t, url.Values{
		"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {code},
		"redirect_uri": {testRedirect}, "code_verifier": {verifier}, "resource": {e.o.resource},
	})
}

// callMCP sends one MCP request with the access token and returns the status.
func (e *oauthEnv) callMCP(t *testing.T, accessToken string) *http.Response {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-06-18")
	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

// TestAnMCPClientConnectsThroughOAuth runs the whole flow with the MCP SDK's
// own OAuth client, as Claude would: discovery, registration, consent, token,
// and a tool call that acts as the person who allowed it.
func TestAnMCPClientConnectsThroughOAuth(t *testing.T) {
	e := newOAuthEnv(t)
	handler, err := mcpauth.NewAuthorizationCodeHandler(&mcpauth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &mcpauth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				ClientName:              "SDK client",
				RedirectURIs:            []string{testRedirect},
				TokenEndpointAuthMethod: "none",
				GrantTypes:              []string{"authorization_code", "refresh_token"},
			},
		},
		RedirectURL: testRedirect,
		AuthorizationCodeFetcher: func(_ context.Context, args *mcpauth.AuthorizationArgs) (*mcpauth.AuthorizationResult, error) {
			back, err := e.browse(args.URL, "allow")
			if err != nil {
				return nil, err
			}
			q := back.Query()
			return &mcpauth.AuthorizationResult{Code: q.Get("code"), State: q.Get("state"), Iss: q.Get("iss")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "sdk-client", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: e.o.resource, OAuthHandler: handler}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "whoami"})
	if err != nil {
		t.Fatalf("call whoami: %v", err)
	}
	got, _ := json.Marshal(res.StructuredContent)
	if !strings.Contains(string(got), `"user_id":"u_alice"`) {
		t.Errorf("whoami = %s, want Alice's user id", got)
	}
}

func TestMCPWithoutATokenPointsToTheMetadata(t *testing.T) {
	e := newOAuthEnv(t)
	res := e.callMCP(t, "")
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", res.StatusCode)
	}
	metaURL := e.srv.URL + "/.well-known/oauth-protected-resource/api/mcp"
	if got := res.Header.Get("WWW-Authenticate"); !strings.Contains(got, `resource_metadata="`+metaURL+`"`) {
		t.Errorf("WWW-Authenticate = %q, want it to name %s", got, metaURL)
	}

	var resource oauthex.ProtectedResourceMetadata
	getJSON(t, metaURL, &resource)
	if resource.Resource != e.o.resource || len(resource.AuthorizationServers) != 1 || resource.AuthorizationServers[0] != e.srv.URL {
		t.Errorf("resource metadata = %+v", resource)
	}
	var server map[string]any
	getJSON(t, e.srv.URL+"/.well-known/oauth-authorization-server", &server)
	if server["issuer"] != e.srv.URL || server["token_endpoint"] != e.srv.URL+"/api/oauth/token" {
		t.Errorf("server metadata = %v", server)
	}
}

func getJSON(t *testing.T, u string, v any) {
	t.Helper()
	res, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d", u, res.StatusCode)
	}
	if err := json.NewDecoder(res.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

func TestRegistrationOnlyAcceptsSafeRedirectURIs(t *testing.T) {
	e := newOAuthEnv(t)
	for uri, ok := range map[string]bool{
		"https://claude.ai/api/mcp/auth_callback": true,
		"http://localhost:33418/callback":         true,
		"http://127.0.0.1:5555/cb":                true,
		"com.example.app:/oauth":                  true,
		"http://evil.example/cb":                  false, // plain http to another computer
		"https://claude.ai/cb#fragment":           false,
		"javascript:alert(1)":                     false,
		"/relative":                               false,
	} {
		res, out := e.register(t, `{"redirect_uris":["`+uri+`"],"token_endpoint_auth_method":"none"}`)
		if got := res.StatusCode == http.StatusCreated; got != ok {
			t.Errorf("%s: status %d %v, want accepted=%v", uri, res.StatusCode, out, ok)
		}
	}
}

func TestAuthorizeNeverRedirectsToAnUnregisteredAddress(t *testing.T) {
	e := newOAuthEnv(t)
	clientID := e.registerPublicClient(t)
	req, _ := http.NewRequest(http.MethodGet, e.authorizeURL(clientID, url.Values{"redirect_uri": {"https://evil.example/cb"}}), nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: aliceSession})
	res, err := noRedirects.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest || res.Header.Get("Location") != "" {
		t.Errorf("status %d, Location %q: want a 400 page and no redirect", res.StatusCode, res.Header.Get("Location"))
	}
}

func TestAuthorizeSendsSignedOutPeopleToGoogleAndBack(t *testing.T) {
	e := newOAuthEnv(t)
	authURL := e.authorizeURL(e.registerPublicClient(t), nil)
	res, err := noRedirects.Get(authURL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	loc, _ := url.Parse(res.Header.Get("Location"))
	if res.StatusCode != http.StatusFound || loc.Path != "/api/auth/google/login" {
		t.Fatalf("status %d to %s, want the Google sign-in", res.StatusCode, loc)
	}
	next := loc.Query().Get("next")
	if !safeNext(next) || !strings.HasSuffix(authURL, next) {
		t.Errorf("next = %q, want this authorization request", next)
	}
}

func TestPKCEAndRequestErrorsGoBackToTheClient(t *testing.T) {
	e := newOAuthEnv(t)
	clientID := e.registerPublicClient(t)
	for name, tc := range map[string]struct {
		extra url.Values
		want  string
	}{
		"no PKCE":         {url.Values{"code_challenge": {""}}, "invalid_request"},
		"plain PKCE":      {url.Values{"code_challenge_method": {"plain"}}, "invalid_request"},
		"implicit flow":   {url.Values{"response_type": {"token"}}, "unsupported_response_type"},
		"another server":  {url.Values{"resource": {"https://other.example/mcp"}}, "invalid_target"},
		"person declines": {nil, "access_denied"},
	} {
		decision := "allow"
		if tc.want == "access_denied" {
			decision = "deny"
		}
		var back *url.URL
		if tc.want == "access_denied" {
			var err error
			if back, err = e.browse(e.authorizeURL(clientID, tc.extra), decision); err != nil {
				t.Fatal(err)
			}
		} else {
			res, err := noRedirects.Get(e.authorizeURL(clientID, tc.extra))
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			back, _ = url.Parse(res.Header.Get("Location"))
		}
		q := back.Query()
		if q.Get("error") != tc.want || q.Get("state") != "client-state" || q.Get("code") != "" {
			t.Errorf("%s: sent back to %s, want error=%s with the state and no code", name, back, tc.want)
		}
	}
}

func TestConsentMustComeFromTheConsentPage(t *testing.T) {
	e := newOAuthEnv(t)
	clientID := e.registerPublicClient(t)
	form := url.Values{
		"decision": {"allow"}, "client_id": {clientID}, "redirect_uri": {testRedirect}, "response_type": {"code"},
		"code_challenge": {challengeFor(testVerifier)}, "code_challenge_method": {"S256"},
		"csrf": {"guessed"},
	}
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/oauth/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: aliceSession})
	res, err := noRedirects.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("status = %d, want 403 for a forged form", res.StatusCode)
	}
}

func TestACodeNeedsTheVerifierAndWorksOnce(t *testing.T) {
	e := newOAuthEnv(t)
	clientID, code := e.approvedCode(t)

	if status, out := e.exchange(t, clientID, code, "wrong-"+testVerifier); status != http.StatusBadRequest || out["error"] != "invalid_grant" {
		t.Fatalf("wrong verifier: %d %v, want invalid_grant", status, out)
	}
	// The failed try above used the code up, as a stolen code would be. Get a fresh one.
	clientID, code = e.approvedCode(t)
	status, tokens := e.exchange(t, clientID, code, testVerifier)
	if status != http.StatusOK {
		t.Fatalf("exchange: %d %v", status, tokens)
	}
	access := tokens["access_token"].(string)
	if res := e.callMCP(t, access); res.StatusCode != http.StatusOK {
		t.Fatalf("MCP with the new token: status %d", res.StatusCode)
	}

	// The same code a second time: refused, and the tokens from the first use revoked.
	if status, out := e.exchange(t, clientID, code, testVerifier); out["error"] != "invalid_grant" {
		t.Fatalf("second use: %d %v, want invalid_grant", status, out)
	}
	if res := e.callMCP(t, access); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("token from a replayed code: status %d, want 401", res.StatusCode)
	}
}

func TestACodeOnlyWorksForItsClient(t *testing.T) {
	e := newOAuthEnv(t)
	_, code := e.approvedCode(t)
	other := e.registerPublicClient(t)
	if _, out := e.exchange(t, other, code, testVerifier); out["error"] != "invalid_grant" {
		t.Errorf("another client's code: %v, want invalid_grant", out)
	}
}

func TestRefreshTokensRotateAndAReplayRevokesThem(t *testing.T) {
	e := newOAuthEnv(t)
	clientID, code := e.approvedCode(t)
	_, first := e.exchange(t, clientID, code, testVerifier)
	refresh := func(token string) (int, map[string]any) {
		return e.token(t, url.Values{"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {token}})
	}

	status, second := refresh(first["refresh_token"].(string))
	if status != http.StatusOK || second["refresh_token"] == first["refresh_token"] {
		t.Fatalf("refresh: %d %v, want a new refresh token", status, second)
	}
	if res := e.callMCP(t, second["access_token"].(string)); res.StatusCode != http.StatusOK {
		t.Fatalf("refreshed access token: status %d", res.StatusCode)
	}

	// Someone replays the first refresh token: refused, and every token of
	// this approval stops working, so the person connects again.
	if _, out := refresh(first["refresh_token"].(string)); out["error"] != "invalid_grant" {
		t.Fatalf("replayed refresh token: %v, want invalid_grant", out)
	}
	if res := e.callMCP(t, second["access_token"].(string)); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("access token after a replay: status %d, want 401", res.StatusCode)
	}
	if _, out := refresh(second["refresh_token"].(string)); out["error"] != "invalid_grant" {
		t.Errorf("newest refresh token after a replay: %v, want invalid_grant", out)
	}
}

func TestAccessTokensExpireAndEndWithTheAccount(t *testing.T) {
	e := newOAuthEnv(t)
	clientID, code := e.approvedCode(t)
	_, tokens := e.exchange(t, clientID, code, testVerifier)
	access := tokens["access_token"].(string)

	e.clock = accessLifetime + time.Minute
	if res := e.callMCP(t, access); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("expired token: status %d, want 401", res.StatusCode)
	}
	e.clock = 0
	e.aliceGone = true // deleted, or removed from ALLOWED_EMAILS
	if res := e.callMCP(t, access); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("token of a removed account: status %d, want 401", res.StatusCode)
	}
}

func TestAClientWithASecretMustSendIt(t *testing.T) {
	e := newOAuthEnv(t)
	res, reg := e.register(t, `{"client_name":"Server app","redirect_uris":["`+testRedirect+`"],"token_endpoint_auth_method":"client_secret_post"}`)
	if res.StatusCode != http.StatusCreated || reg["client_secret"] == nil {
		t.Fatalf("register: %d %v, want a client secret", res.StatusCode, reg)
	}
	clientID := reg["client_id"].(string)
	back, err := e.browse(e.authorizeURL(clientID, nil), "allow")
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {back.Query().Get("code")},
		"redirect_uri": {testRedirect}, "code_verifier": {testVerifier},
	}
	if status, out := e.token(t, form); status != http.StatusUnauthorized || out["error"] != "invalid_client" {
		t.Errorf("no secret: %d %v, want 401 invalid_client", status, out)
	}
}

func TestStoredGrantsHoldOnlyHashes(t *testing.T) {
	e := newOAuthEnv(t)
	clientID, code := e.approvedCode(t)
	_, tokens := e.exchange(t, clientID, code, testVerifier)
	for hash := range e.store.grants {
		for _, v := range []string{code, tokens["access_token"].(string), tokens["refresh_token"].(string)} {
			if hash == v {
				t.Fatal("a token is stored as is")
			}
		}
	}
	if _, err := e.store.grant(context.Background(), hashToken(tokens["access_token"].(string)), grantAccess); errors.Is(err, errNotFound) {
		t.Error("the access token's hash is not stored")
	}
}
