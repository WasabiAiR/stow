package google

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"cloud.google.com/go/storage"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/option"

	"github.com/flyteorg/stow"
)

// Kind represents the name of the location/storage type.
const Kind = "google"
const Protocol = "gs"

const (
	// The service account json blob
	ConfigJSON      = "json"
	ConfigProjectId = "project_id"
	ConfigScopes    = "scopes"
	// ConfigAccessToken is an OAuth2 access token to use as is, in place of a service account key,
	// for example one obtained through workload identity federation. It is not refreshed: build the
	// location again with a new token before it expires. Project ID is optional with a token; only
	// the project-level calls (listing and creating buckets) need it.
	ConfigAccessToken = "access_token"
	// ConfigAccessTokenExpiry is when ConfigAccessToken expires (RFC 3339), optional.
	ConfigAccessTokenExpiry = "access_token_expiry"
	// ConfigServiceAccount is the email of the service account ConfigAccessToken acts as. Signed
	// URLs are signed by it through the IAM Credentials API (signBlob), with the same token: the
	// token needs a scope that allows that call (cloud-platform or iam; a devstorage-only token,
	// or one narrowed by a Credential Access Boundary, cannot), and the account needs
	// iam.serviceAccounts.signBlob on itself. Without it, a token-based location cannot presign.
	ConfigServiceAccount = "service_account"
)

func init() {
	validatefn := validate
	makefn := func(config stow.Config) (stow.Location, error) {
		if err := validate(config); err != nil {
			return nil, err
		}

		// Create a new client
		ctx, client, err := newGoogleStorageClient(config)
		if err != nil {
			return nil, err
		}

		// Create a location with given config and client
		loc := &Location{
			config: config,
			client: client,
			ctx:    ctx,
		}

		return loc, nil
	}

	kindfn := func(u *url.URL) bool {
		return u.Scheme == Kind
	}

	stow.Register(Kind, makefn, kindfn, validatefn)
}

// validate requires a service account key (ConfigJSON, possibly empty for the default credentials)
// with a project ID, or an access token (ConfigAccessToken).
func validate(config stow.Config) error {
	if token, ok := config.Config(ConfigAccessToken); ok && token != "" {
		if expiry, ok := config.Config(ConfigAccessTokenExpiry); ok && expiry != "" {
			if _, err := time.Parse(time.RFC3339, expiry); err != nil {
				return errors.New("access token expiry is not RFC 3339")
			}
		}

		return nil
	}

	if _, ok := config.Config(ConfigJSON); !ok {
		return errors.New("missing JSON configuration")
	}

	if _, ok := config.Config(ConfigProjectId); !ok {
		return errors.New("missing Project ID")
	}

	return nil
}

// Attempts to create a session based on the information given.
func newGoogleStorageClient(config stow.Config) (context.Context, *storage.Client, error) {
	ctx := context.Background()
	if token, ok := config.Config(ConfigAccessToken); ok && token != "" {
		tok := &oauth2.Token{AccessToken: token, TokenType: "Bearer"}
		if expiry, ok := config.Config(ConfigAccessTokenExpiry); ok && expiry != "" {
			tok.Expiry, _ = time.Parse(time.RFC3339, expiry)
		}

		client, err := storage.NewClient(ctx, option.WithTokenSource(oauth2.StaticTokenSource(tok)))
		if err != nil {
			return nil, nil, err
		}

		return ctx, client, nil
	}

	json, _ := config.Config(ConfigJSON)

	scopes := []string{storage.ScopeFullControl}
	if s, ok := config.Config(ConfigScopes); ok && s != "" {
		scopes = strings.Split(s, ",")
	}

	var creds *google.Credentials
	var err error
	if json != "" {
		creds, err = google.CredentialsFromJSON(ctx, []byte(json), scopes...)
		if err != nil {
			return nil, nil, err
		}
	} else {
		creds, err = google.FindDefaultCredentials(ctx, scopes...)
		if err != nil {
			return nil, nil, err
		}
	}

	client, err := storage.NewClient(ctx, option.WithCredentials(creds))
	if err != nil {
		return nil, nil, err
	}
	return ctx, client, nil
}
