package auth

// An OAuth 2.1 authorization server, so MCP clients such as Claude act as the
// person who connected them (the MCP authorization spec).
//
// Who does what:
//   - /mcp is the protected resource: every call needs an access token.
//   - surfalert is also the authorization server that issues those tokens.
//   - Google only proves who the person is (signin.go). It never sees Claude,
//     and Claude never sees a Google token.
//
// The flow, as an MCP client sees it:
//  1. POST /mcp without a token: 401, and WWW-Authenticate points at the
//     protected resource metadata (RFC 9728), which names this server as issuer.
//  2. GET /.well-known/oauth-authorization-server (RFC 8414) lists the endpoints.
//  3. POST /oauth/register (RFC 7591): the client registers its redirect URIs
//     and gets a client_id.
//  4. The browser opens GET /oauth/authorize with a PKCE challenge. The person
//     signs in with Google if they have not, sees which app is asking and where
//     it will be sent, and allows it. The browser goes back to the client with a
//     one-time code.
//  5. POST /oauth/token trades the code and the PKCE verifier for an access
//     token (1 hour) and a refresh token (30 days, replaced on every use).
//  6. POST /mcp with "Authorization: Bearer <access token>": the tools act on
//     that person's account only.

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"go.mongodb.org/mongo-driver/mongo"
)

const (
	codeLifetime    = 5 * time.Minute
	accessLifetime  = time.Hour
	refreshLifetime = 30 * 24 * time.Hour
	maxFormBytes    = 16 << 10
)

type OAuthServer struct {
	issuer   string // PUBLIC_URL, e.g. https://d24jl7hmfq4ngi.cloudfront.net
	resource string // the MCP server's URL, which tokens are bound to
	store    oauthStore
	// currentAccount is the person signed in to the page (signin.go).
	currentAccount func(*http.Request) (Account, error)
	// accountBySub finds an account that may still sign in, or errSignedOut.
	accountBySub func(ctx context.Context, googleSub string) (Account, error)
	now          func() time.Time
}

// NewOAuthServer makes the authorization server for the MCP server at
// publicURL/api/mcp. People sign in to it through s.
func NewOAuthServer(publicURL string, clients, grants *mongo.Collection, s *SignIn) *OAuthServer {
	issuer := strings.TrimRight(publicURL, "/")
	return &OAuthServer{
		issuer:         issuer,
		resource:       issuer + "/api/mcp",
		store:          mongoOAuthStore{clients: clients, grants: grants},
		currentAccount: s.currentAccount,
		accountBySub:   s.accountBySub,
		now:            time.Now,
	}
}

// Resource is the MCP server's URL, which access tokens are issued for.
func (o *OAuthServer) Resource() string { return o.resource }

func (o *OAuthServer) endpoint(path string) string { return o.issuer + "/api" + path }

func (o *OAuthServer) resourceMetadataURL() string {
	return o.issuer + "/.well-known/oauth-protected-resource/api/mcp"
}

// Routes adds the OAuth endpoints, and mcp behind the access token check.
// Tools find the account they act on in the request's token info, whose
// UserID is the account's user id.
func (o *OAuthServer) Routes(mux *http.ServeMux, mcp http.Handler) {
	resourceMeta := mcpauth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               o.resource,
		AuthorizationServers:   []string{o.issuer},
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "SwellWatch",
	})
	// Clients look for the metadata at the root, or with the resource's path appended.
	mux.Handle("/.well-known/oauth-protected-resource", resourceMeta)
	mux.Handle("/.well-known/oauth-protected-resource/api/mcp", resourceMeta)
	mux.Handle("/.well-known/oauth-authorization-server", allowCORS(http.HandlerFunc(o.handleMetadata)))

	mux.Handle("/oauth/register", allowCORS(http.HandlerFunc(o.handleRegister)))
	mux.HandleFunc("GET /oauth/authorize", o.handleAuthorize)
	mux.HandleFunc("POST /oauth/authorize", o.handleConsent)
	mux.Handle("/oauth/token", allowCORS(http.HandlerFunc(o.handleToken)))

	requireToken := mcpauth.RequireBearerToken(o.verifyAccessToken,
		&mcpauth.RequireBearerTokenOptions{ResourceMetadataURL: o.resourceMetadataURL()})
	mux.Handle("/mcp", allowCORS(requireToken(mcp)))
}

// allowCORS lets MCP clients that run in a browser, such as the MCP Inspector,
// call an endpoint. These endpoints read no cookies, only the token or code in
// the request, so another site gains nothing by calling them.
func allowCORS(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Access-Control-Allow-Origin", "*")
		hd.Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		hd.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Mcp-Protocol-Version, Mcp-Session-Id, Last-Event-ID")
		hd.Set("Access-Control-Expose-Headers", "WWW-Authenticate, Mcp-Session-Id")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// ---- metadata (RFC 8414) ----

func (o *OAuthServer) handleMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                o.issuer,
		"authorization_endpoint":                o.endpoint("/oauth/authorize"),
		"token_endpoint":                        o.endpoint("/oauth/token"),
		"registration_endpoint":                 o.endpoint("/oauth/register"),
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none", "client_secret_post", "client_secret_basic"},
		// The redirect back to the client names the issuer (RFC 9207), so a
		// client talking to several servers cannot be handed another's code.
		"authorization_response_iss_parameter_supported": true,
	})
}

// ---- errors ----

// oauthError is an error in the form OAuth clients read (RFC 6749 section 5.2).
type oauthError struct {
	Code        string `json:"error"`
	Description string `json:"error_description,omitempty"`
	status      int
}

func newOAuthError(status int, code, description string) *oauthError {
	return &oauthError{Code: code, Description: description, status: status}
}

func invalidGrant(description string) *oauthError {
	return newOAuthError(http.StatusBadRequest, "invalid_grant", description)
}

func (e *oauthError) write(w http.ResponseWriter) {
	if e.Code == "invalid_client" {
		w.Header().Set("WWW-Authenticate", `Basic realm="swellwatch"`)
	}
	writeJSON(w, e.status, e)
}

// writeJSON writes v with no-store: OAuth responses carry secrets.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ---- dynamic client registration (RFC 7591) ----

type registration struct {
	RedirectURIs            []string `json:"redirect_uris"`
	ClientName              string   `json:"client_name,omitempty"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	ResponseTypes           []string `json:"response_types,omitempty"`
}

type registered struct {
	registration
	ClientID              string `json:"client_id"`
	ClientSecret          string `json:"client_secret,omitempty"`
	ClientIDIssuedAt      int64  `json:"client_id_issued_at"`
	ClientSecretExpiresAt *int64 `json:"client_secret_expires_at,omitempty"`
}

// POST /oauth/register registers an app. Anyone may register: what keeps an
// app from acting as someone is that the person must allow it on the consent
// page, which names the app and where it will be sent.
func (o *OAuthServer) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req registration
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFormBytes)).Decode(&req); err != nil {
		newOAuthError(http.StatusBadRequest, "invalid_client_metadata", "the body must be a JSON client registration").write(w)
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 {
		newOAuthError(http.StatusBadRequest, "invalid_redirect_uri", "give 1 to 10 redirect_uris").write(w)
		return
	}
	for _, u := range req.RedirectURIs {
		if err := checkRedirectURI(u); err != nil {
			newOAuthError(http.StatusBadRequest, "invalid_redirect_uri", u+": "+err.Error()).write(w)
			return
		}
	}
	if req.TokenEndpointAuthMethod == "" {
		req.TokenEndpointAuthMethod = "client_secret_basic" // the default in RFC 7591
	}
	if !slices.Contains([]string{"none", "client_secret_post", "client_secret_basic"}, req.TokenEndpointAuthMethod) {
		newOAuthError(http.StatusBadRequest, "invalid_client_metadata", "unsupported token_endpoint_auth_method").write(w)
		return
	}
	if len(req.GrantTypes) == 0 {
		req.GrantTypes = []string{"authorization_code"}
	}
	for _, g := range req.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			newOAuthError(http.StatusBadRequest, "invalid_client_metadata", "unsupported grant type "+g).write(w)
			return
		}
	}
	req.ResponseTypes = []string{"code"}
	req.ClientName = strings.TrimSpace(req.ClientName)
	if req.ClientName == "" {
		req.ClientName = "An unnamed app"
	}
	if utf8.RuneCountInString(req.ClientName) > 80 {
		req.ClientName = string([]rune(req.ClientName)[:80])
	}

	now := o.now()
	c := oauthClient{
		ID:           "mcp_" + randomToken()[:24],
		Name:         req.ClientName,
		RedirectURIs: req.RedirectURIs,
		AuthMethod:   req.TokenEndpointAuthMethod,
		CreatedAt:    now,
	}
	out := registered{registration: req, ClientID: c.ID, ClientIDIssuedAt: now.Unix()}
	if c.AuthMethod != "none" {
		secret := randomToken()
		c.SecretHash = hashToken(secret)
		never := int64(0)
		out.ClientSecret, out.ClientSecretExpiresAt = secret, &never
	}
	if err := o.store.addClient(r.Context(), c); err != nil {
		log.Printf("oauth: register client: %v", err)
		newOAuthError(http.StatusInternalServerError, "server_error", "").write(w)
		return
	}
	log.Printf("oauth: registered %q as %s, redirect URIs %v", c.Name, c.ID, c.RedirectURIs)
	writeJSON(w, http.StatusCreated, out)
}

// checkRedirectURI allows https, http to this computer (apps such as Claude
// Code listen on a local port), and an app's own scheme such as
// com.example.app:/callback (RFC 8252).
func checkRedirectURI(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return errors.New("not an absolute URL")
	}
	if strings.Contains(raw, "#") {
		return errors.New("must not have a fragment")
	}
	switch {
	case u.Scheme == "https" && u.Host != "":
		return nil
	case u.Scheme == "http" && isLoopback(u.Hostname()):
		return nil
	case strings.Contains(u.Scheme, ".") && u.Scheme != "javascript":
		return nil
	}
	return errors.New("must be https, http on localhost, or an app's own scheme such as com.example.app")
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ---- authorization: GET shows the consent page, POST records the answer ----

type authRequest struct {
	client      oauthClient
	redirectURI string
	state       string
	challenge   string
	resource    string
	scope       string
}

// parseAuthorize checks an authorization request. A problem with the client or
// its redirect URI is shown on a page (pageErr): redirecting to an address that
// was not checked would turn this server into an open redirect. Other problems
// are sent back to the client (clientErr).
func (o *OAuthServer) parseAuthorize(ctx context.Context, q url.Values) (req authRequest, pageErr string, clientErr *oauthError) {
	c, err := o.store.client(ctx, q.Get("client_id"))
	if errors.Is(err, errNotFound) {
		return req, "This app is not registered with SwellWatch. Start connecting again from the app.", nil
	}
	if err != nil {
		log.Printf("oauth: load client: %v", err)
		return req, "Something went wrong on our side. Please try again.", nil
	}
	redirectURI := q.Get("redirect_uri")
	if redirectURI == "" && len(c.RedirectURIs) == 1 {
		redirectURI = c.RedirectURIs[0]
	}
	if !slices.Contains(c.RedirectURIs, redirectURI) {
		return req, "The app asked to be sent to an address it did not register, so SwellWatch stopped here.", nil
	}
	req = authRequest{
		client:      c,
		redirectURI: redirectURI,
		state:       q.Get("state"),
		challenge:   q.Get("code_challenge"),
		resource:    q.Get("resource"),
		scope:       q.Get("scope"),
	}
	switch {
	case q.Get("response_type") != "code":
		return req, "", newOAuthError(0, "unsupported_response_type", "only response_type=code is supported")
	case q.Get("code_challenge_method") != "S256" || len(req.challenge) != 43:
		return req, "", newOAuthError(0, "invalid_request", "PKCE with code_challenge_method=S256 is required")
	case req.resource != "" && req.resource != o.resource:
		return req, "", newOAuthError(0, "invalid_target", "this server only issues tokens for "+o.resource)
	}
	req.resource = o.resource
	return req, "", nil
}

// GET /oauth/authorize, opened in the browser by the client.
func (o *OAuthServer) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	req, pageErr, clientErr := o.parseAuthorize(r.Context(), r.URL.Query())
	if pageErr != "" {
		o.errorPage(w, http.StatusBadRequest, pageErr)
		return
	}
	if clientErr != nil {
		o.sendBack(w, r, req, url.Values{"error": {clientErr.Code}, "error_description": {clientErr.Description}})
		return
	}
	acct, err := o.currentAccount(r)
	if errors.Is(err, ErrSignedOut) {
		// Sign in with Google first, then come back to this same request.
		next := "/api/oauth/authorize?" + r.URL.RawQuery
		http.Redirect(w, r, o.endpoint("/auth/google/login")+"?next="+url.QueryEscape(next), http.StatusFound)
		return
	}
	if err != nil {
		log.Printf("oauth: load session: %v", err)
		o.errorPage(w, http.StatusInternalServerError, "Something went wrong on our side. Please try again.")
		return
	}
	o.consentPage(w, r, req, acct)
}

// POST /oauth/authorize, sent by the consent page's buttons.
func (o *OAuthServer) handleConsent(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		o.errorPage(w, http.StatusBadRequest, "The form could not be read.")
		return
	}
	acct, err := o.currentAccount(r)
	if err != nil {
		o.errorPage(w, http.StatusUnauthorized, "Your sign-in has ended. Start connecting again from the app.")
		return
	}
	// The form carries a value only SwellWatch's own page can know, so another
	// site cannot submit "allow" on the person's behalf.
	if subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf")), []byte(consentToken(r))) != 1 {
		o.errorPage(w, http.StatusForbidden, "This request did not come from SwellWatch's consent page.")
		return
	}
	// The hidden fields came back from the browser, so check them all again.
	req, pageErr, clientErr := o.parseAuthorize(r.Context(), r.PostForm)
	if pageErr != "" {
		o.errorPage(w, http.StatusBadRequest, pageErr)
		return
	}
	if clientErr != nil {
		o.sendBack(w, r, req, url.Values{"error": {clientErr.Code}, "error_description": {clientErr.Description}})
		return
	}
	if r.PostForm.Get("decision") != "allow" {
		o.sendBack(w, r, req, url.Values{"error": {"access_denied"}})
		return
	}

	code := randomToken()
	now := o.now()
	err = o.store.addGrant(r.Context(), grant{
		Hash:          hashToken(code),
		Kind:          grantCode,
		Family:        randomToken(),
		ClientID:      req.client.ID,
		GoogleSub:     acct.GoogleSub,
		Resource:      req.resource,
		Scope:         req.scope,
		IssuedAt:      now,
		ExpiresAt:     now.Add(codeLifetime),
		RedirectURI:   req.redirectURI,
		CodeChallenge: req.challenge,
	})
	if err != nil {
		log.Printf("oauth: save code: %v", err)
		o.sendBack(w, r, req, url.Values{"error": {"server_error"}})
		return
	}
	log.Printf("oauth: user %s allowed %q (%s)", acct.UserID, req.client.Name, req.client.ID)
	o.sendBack(w, r, req, url.Values{"code": {code}})
}

// sendBack redirects the browser to the client with the result, the client's
// state, and this server's issuer.
func (o *OAuthServer) sendBack(w http.ResponseWriter, r *http.Request, req authRequest, result url.Values) {
	u, _ := url.Parse(req.redirectURI) // checked at registration
	q := u.Query()
	for k, v := range result {
		if v[0] != "" {
			q[k] = v
		}
	}
	if req.state != "" {
		q.Set("state", req.state)
	}
	q.Set("iss", o.issuer)
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// consentToken is the consent form's anti-forgery value, derived from the
// session cookie, which other sites cannot read.
func consentToken(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	return hashToken("consent:" + c.Value)
}

// ---- token endpoint ----

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope,omitempty"`
}

// POST /oauth/token trades a code or a refresh token for new tokens.
func (o *OAuthServer) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		newOAuthError(http.StatusBadRequest, "invalid_request", "the body must be form-encoded").write(w)
		return
	}
	client, oerr := o.authenticateClient(r)
	if oerr != nil {
		oerr.write(w)
		return
	}
	var tokens tokenResponse
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		tokens, oerr = o.exchangeCode(r.Context(), client, r.PostForm)
	case "refresh_token":
		tokens, oerr = o.refresh(r.Context(), client, r.PostForm)
	default:
		oerr = newOAuthError(http.StatusBadRequest, "unsupported_grant_type", "use authorization_code or refresh_token")
	}
	if oerr != nil {
		oerr.write(w)
		return
	}
	writeJSON(w, http.StatusOK, tokens)
}

// authenticateClient finds the client. A client registered with a secret
// must send it, in the Authorization header or the form.
func (o *OAuthServer) authenticateClient(r *http.Request) (oauthClient, *oauthError) {
	id, secret, basic := r.BasicAuth()
	if basic {
		// RFC 6749 form-encodes the id and secret before Basic encoding.
		id, _ = url.QueryUnescape(id)
		secret, _ = url.QueryUnescape(secret)
	} else {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	unknown := newOAuthError(http.StatusUnauthorized, "invalid_client", "unknown client or wrong secret")
	if id == "" {
		return oauthClient{}, unknown
	}
	c, err := o.store.client(r.Context(), id)
	if errors.Is(err, errNotFound) {
		return c, unknown
	}
	if err != nil {
		log.Printf("oauth: load client: %v", err)
		return c, newOAuthError(http.StatusInternalServerError, "server_error", "")
	}
	if c.SecretHash != "" && subtle.ConstantTimeCompare([]byte(hashToken(secret)), []byte(c.SecretHash)) != 1 {
		return c, unknown
	}
	return c, nil
}

func (o *OAuthServer) exchangeCode(ctx context.Context, client oauthClient, form url.Values) (tokenResponse, *oauthError) {
	code := form.Get("code")
	if code == "" {
		return tokenResponse{}, newOAuthError(http.StatusBadRequest, "invalid_request", "code is required")
	}
	g, reused, err := o.store.useGrant(ctx, hashToken(code), grantCode, o.now())
	switch {
	case errors.Is(err, errNotFound):
		return tokenResponse{}, invalidGrant("unknown or expired code")
	case err != nil:
		log.Printf("oauth: use code: %v", err)
		return tokenResponse{}, newOAuthError(http.StatusInternalServerError, "server_error", "")
	case reused:
		// A code is used once. A second try means someone else has it: revoke
		// the tokens the first use produced (RFC 9700 section 4.5).
		o.revoke(ctx, g, "authorization code used twice")
		return tokenResponse{}, invalidGrant("code already used")
	case o.now().After(g.ExpiresAt):
		return tokenResponse{}, invalidGrant("code expired")
	case g.ClientID != client.ID:
		return tokenResponse{}, invalidGrant("code was issued to another client")
	case form.Get("redirect_uri") != "" && form.Get("redirect_uri") != g.RedirectURI:
		return tokenResponse{}, invalidGrant("redirect_uri does not match the authorization request")
	case !pkceMatches(form.Get("code_verifier"), g.CodeChallenge):
		// Whoever intercepted the code does not have the verifier, which never
		// left the client.
		return tokenResponse{}, invalidGrant("code_verifier does not match the code_challenge")
	case form.Get("resource") != "" && form.Get("resource") != g.Resource:
		return tokenResponse{}, newOAuthError(http.StatusBadRequest, "invalid_target", "resource does not match the authorization request")
	}
	if _, err := o.accountBySub(ctx, g.GoogleSub); err != nil {
		return tokenResponse{}, invalidGrant("the account can no longer sign in")
	}
	return o.issue(ctx, g)
}

// refresh replaces a refresh token with a new access and refresh token. Each
// refresh token works once: if an old one comes back, someone copied it, so
// the whole family is revoked and the person connects again.
func (o *OAuthServer) refresh(ctx context.Context, client oauthClient, form url.Values) (tokenResponse, *oauthError) {
	token := form.Get("refresh_token")
	if token == "" {
		return tokenResponse{}, newOAuthError(http.StatusBadRequest, "invalid_request", "refresh_token is required")
	}
	g, reused, err := o.store.useGrant(ctx, hashToken(token), grantRefresh, o.now())
	switch {
	case errors.Is(err, errNotFound):
		return tokenResponse{}, invalidGrant("unknown or expired refresh token")
	case err != nil:
		log.Printf("oauth: use refresh token: %v", err)
		return tokenResponse{}, newOAuthError(http.StatusInternalServerError, "server_error", "")
	case reused:
		o.revoke(ctx, g, "refresh token used twice")
		return tokenResponse{}, invalidGrant("refresh token already used; connect again")
	case g.ClientID != client.ID:
		o.revoke(ctx, g, "refresh token sent by another client")
		return tokenResponse{}, invalidGrant("refresh token was issued to another client")
	case o.now().After(g.ExpiresAt):
		return tokenResponse{}, invalidGrant("refresh token expired; connect again")
	case form.Get("resource") != "" && form.Get("resource") != g.Resource:
		return tokenResponse{}, newOAuthError(http.StatusBadRequest, "invalid_target", "resource does not match the original authorization")
	}
	if _, err := o.accountBySub(ctx, g.GoogleSub); err != nil {
		o.revoke(ctx, g, "account can no longer sign in")
		return tokenResponse{}, invalidGrant("the account can no longer sign in")
	}
	return o.issue(ctx, g)
}

func (o *OAuthServer) revoke(ctx context.Context, g grant, why string) {
	log.Printf("oauth: revoking every token of client %s for this approval: %s", g.ClientID, why)
	if err := o.store.revokeFamily(ctx, g.Family); err != nil {
		log.Printf("oauth: revoke: %v", err)
	}
}

// issue makes a new access token and refresh token in from's family.
func (o *OAuthServer) issue(ctx context.Context, from grant) (tokenResponse, *oauthError) {
	now := o.now()
	// The prefixes let secret scanners (and people) recognize a leaked token.
	access, refresh := "sw_at_"+randomToken(), "sw_rt_"+randomToken()
	base := grant{Family: from.Family, ClientID: from.ClientID, GoogleSub: from.GoogleSub,
		Resource: from.Resource, Scope: from.Scope, IssuedAt: now}

	a := base
	a.Hash, a.Kind, a.ExpiresAt = hashToken(access), grantAccess, now.Add(accessLifetime)
	rt := base
	rt.Hash, rt.Kind, rt.ExpiresAt = hashToken(refresh), grantRefresh, now.Add(refreshLifetime)
	for _, g := range []grant{a, rt} {
		if err := o.store.addGrant(ctx, g); err != nil {
			log.Printf("oauth: save token: %v", err)
			return tokenResponse{}, newOAuthError(http.StatusInternalServerError, "server_error", "")
		}
	}
	return tokenResponse{
		AccessToken:  access,
		TokenType:    "Bearer",
		ExpiresIn:    int(accessLifetime.Seconds()),
		RefreshToken: refresh,
		Scope:        from.Scope,
	}, nil
}

// pkceMatches checks the verifier against the S256 challenge: the challenge
// is base64url(SHA-256(verifier)).
func pkceMatches(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

// ---- the resource side: checking access tokens on /mcp ----

// verifyAccessToken is the check mcpauth.RequireBearerToken runs on every /mcp
// request. The returned UserID is the account the tools act on.
func (o *OAuthServer) verifyAccessToken(ctx context.Context, token string, _ *http.Request) (*mcpauth.TokenInfo, error) {
	g, err := o.store.grant(ctx, hashToken(token), grantAccess)
	switch {
	case errors.Is(err, errNotFound):
		return nil, mcpauth.ErrInvalidToken
	case err != nil:
		return nil, err
	case o.now().After(g.ExpiresAt):
		return nil, mcpauth.ErrInvalidToken
	case g.Resource != o.resource:
		// A token issued for another server must not work here (RFC 8707).
		return nil, mcpauth.ErrInvalidToken
	}
	acct, err := o.accountBySub(ctx, g.GoogleSub)
	if errors.Is(err, ErrSignedOut) {
		return nil, mcpauth.ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	return &mcpauth.TokenInfo{UserID: acct.UserID, Expiration: g.ExpiresAt, Scopes: strings.Fields(g.Scope)}, nil
}

// ---- pages ----

var consentTmpl = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Connect {{.App}} to SwellWatch</title>
<style>
body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:#f4efe6;color:#2b2b2b;margin:0;padding:48px 16px}
main{max-width:420px;margin:auto;background:#fff;border-radius:16px;padding:28px;box-shadow:0 2px 12px rgba(0,0,0,.08)}
h1{font-size:1.3rem;margin:0 0 12px}ul{padding-left:20px;line-height:1.6}.who,.small{color:#666;font-size:.9rem}
code{background:#f4efe6;padding:1px 5px;border-radius:4px;word-break:break-all}
.row{display:flex;gap:12px;margin-top:20px}button{flex:1;padding:12px;border-radius:10px;font-size:1rem;cursor:pointer;border:1px solid #3e5a3d}
.allow{background:#3e5a3d;color:#fff}.deny{background:#fff;color:#3e5a3d}a{color:#3e5a3d}
</style></head><body><main>
<h1>Connect <strong>{{.App}}</strong> to your SwellWatch account?</h1>
<p class="who">Signed in as {{.Name}} ({{.Email}}). <a href="{{.SwitchURL}}">Not you?</a></p>
<p>It will be able to:</p>
<ul><li>read your spot, ranges and report time</li><li>change your settings</li><li>read your recent reports</li></ul>
<p class="small">After you choose, you will be sent to <code>{{.Destination}}</code>. Only allow apps you started connecting yourself.</p>
<form method="post">
{{range $k, $v := .Fields}}<input type="hidden" name="{{$k}}" value="{{$v}}">
{{end}}<div class="row"><button class="deny" name="decision" value="deny">Cancel</button>
<button class="allow" name="decision" value="allow">Allow</button></div>
</form></main></body></html>`))

var errorTmpl = template.Must(template.New("error").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>SwellWatch</title>
<style>body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:#f4efe6;margin:0;padding:48px 16px}
main{max-width:420px;margin:auto;background:#fff;border-radius:16px;padding:28px}</style></head>
<body><main><h1>Could not connect</h1><p>{{.}}</p></main></body></html>`))

// pageHeaders keep the pages out of caches and out of frames, so another site
// cannot overlay the Allow button with something else (clickjacking).
func pageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
}

func (o *OAuthServer) consentPage(w http.ResponseWriter, r *http.Request, req authRequest, acct Account) {
	dest, _ := url.Parse(req.redirectURI)
	destination := dest.Scheme + "://" + dest.Host
	if dest.Host == "" {
		destination = dest.Scheme + ":" // an app's own scheme
	}
	switchURL := o.endpoint("/auth/google/login") + "?next=" + url.QueryEscape("/api/oauth/authorize?"+r.URL.RawQuery)
	fields := map[string]string{
		"client_id":             req.client.ID,
		"redirect_uri":          req.redirectURI,
		"response_type":         "code",
		"state":                 req.state,
		"code_challenge":        req.challenge,
		"code_challenge_method": "S256",
		"resource":              req.resource,
		"scope":                 req.scope,
		"csrf":                  consentToken(r),
	}
	pageHeaders(w)
	_ = consentTmpl.Execute(w, map[string]any{
		"App": req.client.Name, "Name": acct.Name, "Email": acct.Email,
		"Destination": destination, "SwitchURL": switchURL, "Fields": fields,
	})
}

func (o *OAuthServer) errorPage(w http.ResponseWriter, status int, msg string) {
	pageHeaders(w)
	w.WriteHeader(status)
	_ = errorTmpl.Execute(w, msg)
}
