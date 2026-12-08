// Sign-in with Google, using OpenID Connect's authorization code flow with PKCE.
//
//  1. GET /auth/google/login makes a random state, nonce and PKCE verifier,
//     keeps them in a short-lived cookie, and sends the browser to Google.
//  2. Google sends the browser back to GET /auth/google/callback with a code.
//     The state must match the cookie (so nobody can finish a sign-in they did
//     not start); the code and the verifier are traded for tokens; and the ID
//     token is verified: Google's signature, our client id, the issuer, the
//     expiry and our nonce.
//  3. The Google account (its stable subject id, not the email) is found or
//     created, a session starts, and the browser gets a session cookie.
//
// The session cookie holds only a random token. The server stores its SHA-256
// hash in the sessions collection, so a stolen database does not hand out live
// sessions, and signing out ends the session on the server too.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"swellwatch/shared"

	"github.com/coreos/go-oidc/v3/oidc"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const (
	sessionCookie = "swellwatch_session"
	oauthCookie   = "swellwatch_oauth"
	sessionLength = 30 * 24 * time.Hour
	signInWindow  = 10 * time.Minute // time allowed on Google's pages
	googleIssuer  = "https://accounts.google.com"
	googleKeysURL = "https://www.googleapis.com/oauth2/v3/certs"
)

var errSignedOut = errors.New("not signed in")

// account is a person who signed in with Google. UserID is the id the rest of
// SwellWatch uses (preferences, reports, the MCP_USER setting).
type account struct {
	GoogleSub   string    `json:"-" bson:"google_sub"`
	UserID      string    `json:"user_id" bson:"user_id"`
	Email       string    `json:"email" bson:"email"`
	Name        string    `json:"name" bson:"name"`
	Picture     string    `json:"picture,omitempty" bson:"picture,omitempty"`
	CreatedAt   time.Time `json:"-" bson:"created_at"`
	LastLoginAt time.Time `json:"-" bson:"last_login_at"`
}

// googleClaims are the ID token claims SwellWatch uses.
type googleClaims struct {
	Subject       string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	GivenName     string `json:"given_name"`
	Picture       string `json:"picture"`
	Nonce         string `json:"nonce"`
}

// displayName is what the page greets the user with.
func (c googleClaims) displayName() string {
	switch {
	case c.GivenName != "":
		return c.GivenName
	case c.Name != "":
		return c.Name
	default:
		name, _, _ := strings.Cut(c.Email, "@")
		return name
	}
}

// signIn holds the Google sign-in settings and the account and session stores.
type signIn struct {
	oauth     *oauth2.Config // nil when Google sign-in is not configured
	verify    func(ctx context.Context, rawIDToken string) (googleClaims, error)
	accounts  *mongo.Collection
	sessions  *mongo.Collection
	allowed   map[string]bool // lowercase emails allowed to sign in; empty allows anyone
	publicURL string          // where people open the page, e.g. http://localhost:8080
	secure    bool            // send cookies over HTTPS only
}

// newSignIn configures Google sign-in. Without a client id and secret it is
// off: the sign-in button then explains what to set.
func newSignIn(clientID, clientSecret, publicURL, allowedEmails string, accounts, sessions *mongo.Collection) *signIn {
	publicURL = strings.TrimRight(publicURL, "/")
	s := &signIn{
		accounts:  accounts,
		sessions:  sessions,
		allowed:   parseAllowed(allowedEmails),
		publicURL: publicURL,
		secure:    strings.HasPrefix(publicURL, "https://"),
	}
	if clientID == "" || clientSecret == "" {
		log.Println("Google sign-in is off: set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET")
		return s
	}
	s.oauth = &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint:     google.Endpoint,
		// The page's /api prefix is removed before requests reach surfalert.
		RedirectURL: publicURL + "/api/auth/google/callback",
		Scopes:      []string{oidc.ScopeOpenID, "email", "profile"},
	}
	// Google's signing keys are fetched on first use and cached.
	verifier := oidc.NewVerifier(googleIssuer,
		oidc.NewRemoteKeySet(context.Background(), googleKeysURL),
		&oidc.Config{ClientID: clientID})
	s.verify = func(ctx context.Context, raw string) (googleClaims, error) {
		var c googleClaims
		token, err := verifier.Verify(ctx, raw)
		if err != nil {
			return c, err
		}
		if err := token.Claims(&c); err != nil {
			return c, err
		}
		c.Nonce = token.Nonce
		return c, nil
	}
	log.Printf("Google sign-in is on; redirect URI %s", s.oauth.RedirectURL)
	if len(s.allowed) > 0 {
		log.Printf("sign-in limited to %d email addresses (ALLOWED_EMAILS)", len(s.allowed))
	}
	return s
}

func parseAllowed(list string) map[string]bool {
	allowed := map[string]bool{}
	for _, email := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' }) {
		allowed[strings.ToLower(email)] = true
	}
	return allowed
}

func (s *signIn) mayEnter(email string) bool {
	return len(s.allowed) == 0 || s.allowed[strings.ToLower(email)]
}

func createAuthIndexes(ctx context.Context, accounts, sessions *mongo.Collection) error {
	if _, err := accounts.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "google_sub", Value: 1}}, Options: options.Index().SetUnique(true)},
		{Keys: bson.D{{Key: "user_id", Value: 1}}, Options: options.Index().SetUnique(true)},
	}); err != nil {
		return fmt.Errorf("create accounts indexes: %w", err)
	}
	// MongoDB deletes sessions once they expire.
	if _, err := sessions.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "expires_at", Value: 1}},
		Options: options.Index().SetExpireAfterSeconds(0),
	}); err != nil {
		return fmt.Errorf("create sessions index: %w", err)
	}
	return nil
}

// GET /auth/google/login sends the browser to Google's sign-in page.
func (s *signIn) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.oauth == nil {
		s.backToPage(w, r, "not_configured")
		return
	}
	state, nonce, verifier := randomToken(), randomToken(), oauth2.GenerateVerifier()
	http.SetCookie(w, s.cookie(oauthCookie, state+"."+nonce+"."+verifier, signInWindow))
	target := s.oauth.AuthCodeURL(state,
		oidc.Nonce(nonce),
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("prompt", "select_account"))
	http.Redirect(w, r, target, http.StatusFound)
}

// GET /auth/google/callback finishes the sign-in Google sent the browser back from.
func (s *signIn) handleCallback(w http.ResponseWriter, r *http.Request) {
	if s.oauth == nil {
		s.backToPage(w, r, "not_configured")
		return
	}
	// The sign-in cookie is used once, whatever happens next.
	http.SetCookie(w, s.cookie(oauthCookie, "", -1))

	q := r.URL.Query()
	if q.Get("error") != "" { // e.g. access_denied when the user cancels
		s.backToPage(w, r, "cancelled")
		return
	}
	saved, err := r.Cookie(oauthCookie)
	if err != nil {
		s.backToPage(w, r, "expired") // more than signInWindow on Google's pages, or cookies blocked
		return
	}
	state, nonce, verifier, ok := splitSignInCookie(saved.Value)
	if !ok || q.Get("state") == "" || q.Get("state") != state {
		log.Printf("sign-in: state does not match")
		s.backToPage(w, r, "failed")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	token, err := s.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		log.Printf("sign-in: exchange code: %v", err)
		s.backToPage(w, r, "failed")
		return
	}
	rawIDToken, _ := token.Extra("id_token").(string)
	claims, err := s.verify(ctx, rawIDToken)
	if err != nil {
		log.Printf("sign-in: verify ID token: %v", err)
		s.backToPage(w, r, "failed")
		return
	}
	switch {
	case claims.Nonce != nonce:
		log.Printf("sign-in: nonce does not match")
		s.backToPage(w, r, "failed")
		return
	case claims.Email == "" || !claims.EmailVerified:
		s.backToPage(w, r, "unverified_email")
		return
	case !s.mayEnter(claims.Email):
		log.Printf("sign-in: %s is not in ALLOWED_EMAILS", claims.Email)
		s.backToPage(w, r, "not_allowed")
		return
	}

	acct, err := s.saveAccount(ctx, claims)
	if err != nil {
		log.Printf("sign-in: save account for %s: %v", claims.Email, err)
		s.backToPage(w, r, "failed")
		return
	}
	sessionToken, err := s.startSession(ctx, acct.GoogleSub)
	if err != nil {
		log.Printf("sign-in: start session for %s: %v", acct.UserID, err)
		s.backToPage(w, r, "failed")
		return
	}
	http.SetCookie(w, s.cookie(sessionCookie, sessionToken, sessionLength))
	log.Printf("sign-in: %s signed in as user %s", acct.Email, acct.UserID)
	http.Redirect(w, r, s.publicURL+"/", http.StatusFound)
}

// POST /auth/logout ends the session.
func (s *signIn) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if _, err := s.sessions.DeleteOne(ctx, bson.M{"_id": hashToken(c.Value)}); err != nil {
			log.Printf("sign out: %v", err)
		}
	}
	http.SetCookie(w, s.cookie(sessionCookie, "", -1))
	w.WriteHeader(http.StatusNoContent)
}

// saveAccount finds or creates the account for a Google user and refreshes
// their email, name and picture, which can change on Google's side.
func (s *signIn) saveAccount(ctx context.Context, c googleClaims) (account, error) {
	now := time.Now()
	var acct account
	err := s.accounts.FindOneAndUpdate(ctx,
		bson.M{"google_sub": c.Subject},
		bson.M{
			"$set": bson.M{"email": c.Email, "name": c.displayName(), "picture": c.Picture, "last_login_at": now},
			// A new account gets a random user id. The email is not used as the id:
			// it can change, and it would show up in report ids and logs.
			"$setOnInsert": bson.M{"user_id": "u_" + shared.NewID()[:16], "created_at": now},
		},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&acct)
	return acct, err
}

func (s *signIn) startSession(ctx context.Context, googleSub string) (string, error) {
	token := randomToken()
	_, err := s.sessions.InsertOne(ctx, bson.M{
		"_id":        hashToken(token),
		"google_sub": googleSub,
		"created_at": time.Now(),
		"expires_at": time.Now().Add(sessionLength),
	})
	return token, err
}

// currentAccount returns the signed-in account, or errSignedOut.
func (s *signIn) currentAccount(r *http.Request) (account, error) {
	var acct account
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return acct, errSignedOut
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var sess struct {
		GoogleSub string `bson:"google_sub"`
	}
	// The TTL index removes expired sessions within a minute or so; the
	// expires_at filter covers that gap.
	err = s.sessions.FindOne(ctx, bson.M{"_id": hashToken(c.Value), "expires_at": bson.M{"$gt": time.Now()}}).Decode(&sess)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return acct, errSignedOut
	}
	if err != nil {
		return acct, err
	}
	err = s.accounts.FindOne(ctx, bson.M{"google_sub": sess.GoogleSub}).Decode(&acct)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return acct, errSignedOut // the account was deleted
	}
	return acct, err
}

// signedIn wraps a handler that needs a signed-in user: 401 otherwise.
func (s *signIn) signedIn(h func(http.ResponseWriter, *http.Request, account)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		acct, err := s.currentAccount(r)
		switch {
		case errors.Is(err, errSignedOut):
			shared.WriteError(w, http.StatusUnauthorized, "sign in first")
		case err != nil:
			log.Printf("load session: %v", err)
			shared.WriteError(w, http.StatusInternalServerError, "failed to load your session")
		default:
			h(w, r, acct)
		}
	}
}

// backToPage returns the browser to the page, which explains what went wrong.
func (s *signIn) backToPage(w http.ResponseWriter, r *http.Request, problem string) {
	http.Redirect(w, r, s.publicURL+"/?signin_error="+url.QueryEscape(problem), http.StatusFound)
}

// cookie makes a cookie for the whole site that scripts cannot read. SameSite
// Lax sends it when Google redirects back (a top-level GET), but not with
// requests that other sites make in the background.
func (s *signIn) cookie(name, value string, maxAge time.Duration) *http.Cookie {
	c := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(maxAge.Seconds()),
	}
	if maxAge < 0 {
		c.MaxAge = -1 // delete
	}
	return c
}

func splitSignInCookie(v string) (state, nonce, verifier string, ok bool) {
	parts := strings.Split(v, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// randomToken returns 256 random bits, base64url-encoded.
func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
