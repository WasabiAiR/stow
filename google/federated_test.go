package google

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/flyteorg/stow"
)

func TestAccessTokenNeedsNoKeyOrProject(t *testing.T) {
	require.NoError(t, validate(stow.ConfigMap{ConfigAccessToken: "ya29.x"}))
	require.NoError(t, validate(stow.ConfigMap{ConfigAccessToken: "ya29.x", ConfigAccessTokenExpiry: "2030-01-01T00:00:00Z"}))
	require.ErrorContains(t, validate(stow.ConfigMap{ConfigAccessToken: "ya29.x", ConfigAccessTokenExpiry: "soon"}), "RFC 3339")
	require.ErrorContains(t, validate(stow.ConfigMap{}), "missing JSON")
	require.ErrorContains(t, validate(stow.ConfigMap{ConfigJSON: ""}), "missing Project ID")
}

func TestAccessTokenLocationSignsAsItsServiceAccount(t *testing.T) {
	loc, err := stow.Dial(Kind, stow.ConfigMap{ConfigAccessToken: "ya29.x", ConfigServiceAccount: "sa@p.iam.gserviceaccount.com"})
	require.NoError(t, err)
	require.Equal(t, "sa@p.iam.gserviceaccount.com", loc.(*Location).serviceAccount())
}

func TestAccessTokenLocationWithoutServiceAccountRefusesToPresign(t *testing.T) {
	loc, err := stow.Dial(Kind, stow.ConfigMap{ConfigAccessToken: "ya29.x"})
	require.NoError(t, err)
	c := &Container{name: "b", client: loc.(*Location).client, tokenOnly: loc.(*Location).tokenOnly()}
	_, err = c.PreSignRequest(context.Background(), stow.ClientMethodGet, "k", stow.PresignRequestParams{})
	require.ErrorContains(t, err, "service_account")
}
