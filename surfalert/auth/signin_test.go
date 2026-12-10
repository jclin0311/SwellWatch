package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

// testSignIn is a configured sign-in whose token endpoint is tokenURL and whose
// ID token check returns claims.
func testSignIn(tokenURL, allowed string, claims googleClaims) *SignIn {
	return &SignIn{
		oauth: &oauth2.Config{
			ClientID:     "client-id",
			ClientSecret: "client-secret",
			Endpoint:     oauth2.Endpoint{AuthURL: "https://accounts.google.com/o/oauth2/auth", TokenURL: tokenURL},
			RedirectURL:  "http://localhost:8080/api/auth/google/callback",
			Scopes:       []string{"openid", "email", "profile"},
		},
		verify:    func(context.Context, string) (googleClaims, error) { return claims, nil },
		allowed:   parseAllowed(allowed),
		publicURL: "http://localhost:8080",
	}
}

func cookieNamed(t *testing.T, res *http.Response, name string) *http.Cookie {
	t.Helper()
	for _, c := range res.Cookies() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %s cookie set", name)
	return nil
}

func signInProblem(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want a redirect", rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc.Query().Get("signin_error")
}

func TestLoginSendsTheBrowserToGoogleWithStateNonceAndPKCE(t *testing.T) {
	s := testSignIn("", "", googleClaims{})
	rec := httptest.NewRecorder()
	s.handleLogin(rec, httptest.NewRequest(http.MethodGet, "/auth/google/login", nil))

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if loc.Host != "accounts.google.com" {
		t.Errorf("redirects to %s, want Google", loc.Host)
	}
	q := loc.Query()
	for _, k := range []string{"state", "nonce", "code_challenge"} {
		if q.Get(k) == "" {
			t.Errorf("no %s in the Google URL", k)
		}
	}
	if q.Get("code_challenge_method") != "S256" {
		t.Errorf("code_challenge_method = %q, want S256", q.Get("code_challenge_method"))
	}
	if q.Get("redirect_uri") != "http://localhost:8080/api/auth/google/callback" {
		t.Errorf("redirect_uri = %q", q.Get("redirect_uri"))
	}

	c := cookieNamed(t, rec.Result(), oauthCookie)
	state, nonce, verifier, _, ok := splitSignInCookie(c.Value)
	if !ok || state != q.Get("state") || nonce != q.Get("nonce") {
		t.Errorf("cookie %q does not hold the state and nonce sent to Google", c.Value)
	}
	if oauth2.S256ChallengeFromVerifier(verifier) != q.Get("code_challenge") {
		t.Error("code_challenge is not derived from the verifier in the cookie")
	}
	if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Secure {
		t.Errorf("cookie flags: HttpOnly=%v SameSite=%v Secure=%v; want HttpOnly, Lax, not Secure on http", c.HttpOnly, c.SameSite, c.Secure)
	}
}

func TestSignInWithoutGoogleConfiguredExplainsItself(t *testing.T) {
	s := &SignIn{publicURL: "http://localhost:8080"}
	for _, path := range []string{"/auth/google/login", "/auth/google/callback?code=x&state=y"} {
		rec := httptest.NewRecorder()
		h := s.handleLogin
		if strings.Contains(path, "callback") {
			h = s.handleCallback
		}
		h(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if got := signInProblem(t, rec); got != "not_configured" {
			t.Errorf("%s: signin_error = %q, want not_configured", path, got)
		}
	}
}

// googleTokenServer stands in for Google's token endpoint. It fails the test
// if called when it should not be, and checks the PKCE verifier when it is.
func googleTokenServer(t *testing.T, wantVerifier string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wantVerifier == "" {
			t.Error("the code was exchanged, but the callback should have stopped before that")
		}
		_ = r.ParseForm()
		if got := r.PostForm.Get("code_verifier"); got != wantVerifier {
			t.Errorf("code_verifier = %q, want %q", got, wantVerifier)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": "raw-id-token"})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func callback(s *SignIn, query, cookie string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/auth/google/callback?"+query, nil)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: oauthCookie, Value: cookie})
	}
	rec := httptest.NewRecorder()
	s.handleCallback(rec, req)
	return rec
}

func TestCallbackStopsBeforeTheExchangeWhenTheRequestIsNotOurs(t *testing.T) {
	srv := googleTokenServer(t, "") // must not be called
	s := testSignIn(srv.URL, "", googleClaims{})
	cookie := "state1.nonce1.verifier1"

	cases := []struct {
		name, query, cookie, want string
	}{
		{"user cancelled on Google", "error=access_denied&state=state1", cookie, "cancelled"},
		{"no sign-in cookie", "code=c&state=state1", "", "expired"},
		{"state differs (forged callback)", "code=c&state=other", cookie, "failed"},
		{"state missing", "code=c", cookie, "failed"},
		{"malformed cookie", "code=c&state=state1", "state1", "failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := callback(s, c.query, c.cookie)
			if got := signInProblem(t, rec); got != c.want {
				t.Errorf("signin_error = %q, want %q", got, c.want)
			}
			// The one-time sign-in cookie is always cleared.
			if got := cookieNamed(t, rec.Result(), oauthCookie); got.MaxAge >= 0 {
				t.Errorf("sign-in cookie not cleared (MaxAge %d)", got.MaxAge)
			}
		})
	}
}

func TestCallbackChecksTheIDToken(t *testing.T) {
	good := googleClaims{Subject: "123", Email: "jc@example.com", EmailVerified: true, Nonce: "nonce1"}
	cases := []struct {
		name    string
		claims  func(googleClaims) googleClaims
		allowed string
		want    string
	}{
		{"nonce differs (replayed token)", func(c googleClaims) googleClaims { c.Nonce = "other"; return c }, "", "failed"},
		{"email not verified", func(c googleClaims) googleClaims { c.EmailVerified = false; return c }, "", "unverified_email"},
		{"not on the allow list", func(c googleClaims) googleClaims { return c }, "someone@example.com", "not_allowed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := googleTokenServer(t, "verifier1")
			s := testSignIn(srv.URL, c.allowed, c.claims(good))
			rec := callback(s, "code=c&state=state1", "state1.nonce1.verifier1")
			if got := signInProblem(t, rec); got != c.want {
				t.Errorf("signin_error = %q, want %q", got, c.want)
			}
			for _, ck := range rec.Result().Cookies() {
				if ck.Name == sessionCookie {
					t.Error("a session cookie was set")
				}
			}
		})
	}
}

func TestSignedInRoutesNeedASession(t *testing.T) {
	s := &SignIn{publicURL: "http://localhost:8080"}
	h := s.SignedIn(func(w http.ResponseWriter, _ *http.Request, _ Account) {
		t.Error("handler ran without a session")
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/me", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestCookiesAreSecureOnHTTPS(t *testing.T) {
	s := NewSignIn("", "", "https://swellwatch.example.com/", "", nil, nil)
	if !s.cookie(sessionCookie, "v", sessionLength).Secure {
		t.Error("cookie not Secure behind an https PUBLIC_URL")
	}
	if s.publicURL != "https://swellwatch.example.com" {
		t.Errorf("publicURL = %q, want the trailing slash removed", s.publicURL)
	}
}

func TestAllowedEmails(t *testing.T) {
	open := &SignIn{allowed: parseAllowed("")}
	if !open.mayEnter("anyone@example.com") {
		t.Error("an empty ALLOWED_EMAILS should let anyone in")
	}
	s := &SignIn{allowed: parseAllowed("JC@example.com, friend@example.com")}
	for email, want := range map[string]bool{
		"jc@example.com":     true, // case does not matter
		"friend@example.com": true,
		"other@example.com":  false,
	} {
		if got := s.mayEnter(email); got != want {
			t.Errorf("mayEnter(%q) = %v, want %v", email, got, want)
		}
	}
}

func TestDisplayName(t *testing.T) {
	cases := []struct {
		c    googleClaims
		want string
	}{
		{googleClaims{GivenName: "Jia", Name: "Jia Lin", Email: "j@example.com"}, "Jia"},
		{googleClaims{Name: "Jia Lin", Email: "j@example.com"}, "Jia Lin"},
		{googleClaims{Email: "surfer@example.com"}, "surfer"},
	}
	for _, c := range cases {
		if got := c.c.displayName(); got != c.want {
			t.Errorf("displayName(%+v) = %q, want %q", c.c, got, c.want)
		}
	}
}

func TestSessionTokensAreStoredHashed(t *testing.T) {
	a, b := randomToken(), randomToken()
	if a == b || len(a) < 43 {
		t.Fatalf("tokens %q and %q are not long random values", a, b)
	}
	if hashToken(a) == a || hashToken(a) != hashToken(a) || len(hashToken(a)) != 64 {
		t.Error("hashToken should be a stable SHA-256 hex digest, not the token itself")
	}
}

func TestSignInOnlyReturnsToAnAuthorizationRequest(t *testing.T) {
	s := testSignIn("", "", googleClaims{})
	for next, kept := range map[string]bool{
		"/api/oauth/authorize?client_id=x&state=y": true,
		"https://evil.example/":                    false,
		"//evil.example/api/oauth/authorize?x":     false,
		"/settings":                                false,
		"/api/oauth/authorize?x\r\nSet-Cookie: a":  false,
	} {
		rec := httptest.NewRecorder()
		s.handleLogin(rec, httptest.NewRequest(http.MethodGet, "/auth/google/login?next="+url.QueryEscape(next), nil))
		_, _, _, got, ok := splitSignInCookie(cookieNamed(t, rec.Result(), oauthCookie).Value)
		if !ok {
			t.Fatalf("%q: unreadable sign-in cookie", next)
		}
		if (got == next) != kept || (!kept && got != "") {
			t.Errorf("next %q: cookie keeps %q, want kept=%v", next, got, kept)
		}
	}
}
