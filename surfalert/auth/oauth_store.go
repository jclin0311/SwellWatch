package auth

// Storage for the OAuth server (oauth.go): registered clients, and grants,
// which are authorization codes, access tokens and refresh tokens.
//
// Like sessions, a grant is stored under the SHA-256 hash of its value, never
// the value itself, so a copy of the database hands out no live tokens. Every
// grant from one approval shares a family id, so when a code or refresh token
// turns up a second time (a sign it was stolen) the whole family is revoked.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	grantCode    = "code"
	grantAccess  = "access"
	grantRefresh = "refresh"
)

var errNotFound = errors.New("not found")

// oauthClient is an app registered through dynamic client registration, such as Claude.
type oauthClient struct {
	ID           string    `bson:"_id"`
	SecretHash   string    `bson:"secret_hash,omitempty"` // empty for public clients, which prove themselves with PKCE alone
	Name         string    `bson:"name"`
	RedirectURIs []string  `bson:"redirect_uris"`
	AuthMethod   string    `bson:"auth_method"`
	CreatedAt    time.Time `bson:"created_at"`
}

// grant is an authorization code, an access token or a refresh token.
type grant struct {
	Hash      string    `bson:"_id"`
	Kind      string    `bson:"kind"`
	Family    string    `bson:"family"`
	ClientID  string    `bson:"client_id"`
	GoogleSub string    `bson:"google_sub"` // the account, as sessions name it
	Resource  string    `bson:"resource"`   // the MCP server the token is for (RFC 8707)
	Scope     string    `bson:"scope,omitempty"`
	IssuedAt  time.Time `bson:"issued_at"`
	ExpiresAt time.Time `bson:"expires_at"`
	UsedAt    time.Time `bson:"used_at,omitempty"` // codes and refresh tokens are good for one use

	// Codes only: what the token request must match.
	RedirectURI   string `bson:"redirect_uri,omitempty"`
	CodeChallenge string `bson:"code_challenge,omitempty"`
}

type oauthStore interface {
	addClient(ctx context.Context, c oauthClient) error
	client(ctx context.Context, id string) (oauthClient, error)
	addGrant(ctx context.Context, g grant) error
	// grant returns a grant by hash and kind, expired or not.
	grant(ctx context.Context, hash, kind string) (grant, error)
	// useGrant marks a one-use grant used and returns it. reused is true when
	// it had been used before.
	useGrant(ctx context.Context, hash, kind string, now time.Time) (g grant, reused bool, err error)
	revokeFamily(ctx context.Context, family string) error
}

type mongoOAuthStore struct {
	clients *mongo.Collection
	grants  *mongo.Collection
}

func createGrantIndexes(ctx context.Context, grants *mongo.Collection) error {
	_, err := grants.Indexes().CreateMany(ctx, []mongo.IndexModel{
		// MongoDB deletes grants once they expire. A used refresh token is kept
		// until then, so a second use is recognized.
		{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)},
		{Keys: bson.D{{Key: "family", Value: 1}}},
	})
	if err != nil {
		return fmt.Errorf("create oauth_grants indexes: %w", err)
	}
	return nil
}

func (s mongoOAuthStore) addClient(ctx context.Context, c oauthClient) error {
	_, err := s.clients.InsertOne(ctx, c)
	return err
}

func (s mongoOAuthStore) client(ctx context.Context, id string) (oauthClient, error) {
	var c oauthClient
	err := s.clients.FindOne(ctx, bson.M{"_id": id}).Decode(&c)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return c, errNotFound
	}
	return c, err
}

func (s mongoOAuthStore) addGrant(ctx context.Context, g grant) error {
	_, err := s.grants.InsertOne(ctx, g)
	return err
}

func (s mongoOAuthStore) grant(ctx context.Context, hash, kind string) (grant, error) {
	var g grant
	err := s.grants.FindOne(ctx, bson.M{"_id": hash, "kind": kind}).Decode(&g)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return g, errNotFound
	}
	return g, err
}

func (s mongoOAuthStore) useGrant(ctx context.Context, hash, kind string, now time.Time) (grant, bool, error) {
	// One atomic read-and-mark: of two requests racing with the same code, only
	// one sees it unused.
	var before grant
	err := s.grants.FindOneAndUpdate(ctx,
		bson.M{"_id": hash, "kind": kind},
		bson.M{"$set": bson.M{"used_at": now}},
		options.FindOneAndUpdate().SetReturnDocument(options.Before),
	).Decode(&before)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return before, false, errNotFound
	}
	return before, !before.UsedAt.IsZero(), err
}

func (s mongoOAuthStore) revokeFamily(ctx context.Context, family string) error {
	_, err := s.grants.DeleteMany(ctx, bson.M{"family": family})
	return err
}
