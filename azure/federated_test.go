package azure

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/flyteorg/stow"
)

// A container SAS opens its container without listing the account's, and presigns by reusing
// the SAS on the blob's URL.
func TestSASLocationOpensItsContainerAndPresignsWithTheSAS(t *testing.T) {
	sasQuery := "sv=2024-08-04&sr=c&sp=racwdl&se=2030-01-01T00%3A00%3A00Z&sig=abc%3D"
	loc, err := stow.Dial(Kind, stow.ConfigMap{ConfigAccount: "acct", ConfigSAS: "?" + sasQuery})
	require.NoError(t, err)

	c, err := loc.Container("runs")
	require.NoError(t, err)
	require.Equal(t, "runs", c.ID())

	resp, err := c.PreSignRequest(context.Background(), stow.ClientMethodGet, "a/b.pb", stow.PresignRequestParams{})
	require.NoError(t, err)

	u, err := url.Parse(resp.Url)
	require.NoError(t, err)
	require.Equal(t, "acct.blob.core.windows.net", u.Host)
	require.Equal(t, "/runs/a/b.pb", u.Path)
	want, _ := url.ParseQuery(sasQuery)
	require.Equal(t, want.Get("sig"), u.Query().Get("sig"))
	require.Equal(t, want.Get("sp"), u.Query().Get("sp"))
}

func TestTokenExpiryMustBeRFC3339(t *testing.T) {
	_, err := stow.Dial(Kind, stow.ConfigMap{ConfigAccount: "acct", ConfigToken: "t", ConfigTokenExpiry: "tomorrow"})
	require.ErrorContains(t, err, "RFC 3339")
}

func sasLocation(t *testing.T, sasQuery string) stow.Location {
	loc, err := stow.Dial(Kind, stow.ConfigMap{ConfigAccount: "acct", ConfigSAS: "?" + sasQuery})
	require.NoError(t, err)
	return loc
}

// An item's URL is shared and logged: it must not carry the location's SAS.
func TestSASItemURLHasNoQuery(t *testing.T) {
	c, err := sasLocation(t, "sv=2024-08-04&sr=c&sp=rl&se=2030-01-01T00%3A00%3A00Z&sig=secret").Container("runs")
	require.NoError(t, err)
	it := &item{container: c.(*container), client: c.(*container).client.NewBlobClient("a/b.pb"), properties: &BlobProps{}}
	u := it.URL()
	require.Empty(t, u.RawQuery)
	require.False(t, u.ForceQuery)
	require.NotContains(t, u.String(), "sig")
	require.Equal(t, "azure", u.Scheme)
}

// A presigned URL names exactly the key, whatever it holds, and carries the SAS as given.
func TestSASPresignEscapesTheNameAndKeepsTheSAS(t *testing.T) {
	raw := "sv=2024-08-04&sr=c&sp=racwdl&skt=2026-12-14T01%3A02%3A03.1234567Z&se=2030-01-01T00%3A00%3A00Z&sig=abc%3D"
	c, err := sasLocation(t, raw).Container("runs")
	require.NoError(t, err)
	for _, key := range []string{"50%25.csv", "a?b", "c#d", "x/../y", "p//q"} {
		resp, err := c.PreSignRequest(context.Background(), stow.ClientMethodGet, key, stow.PresignRequestParams{})
		require.NoError(t, err)
		u, err := url.Parse(resp.Url)
		require.NoError(t, err)
		require.Equal(t, "/runs/"+key, u.Path, key)
		require.Empty(t, u.Fragment, key)
		require.Equal(t, raw, u.RawQuery, key)
	}
}

// A connection failure's error must not carry the SAS.
func TestSASTransportErrorsHaveNoQuery(t *testing.T) {
	tr := redactingTransport{next: failing{}}
	req, _ := http.NewRequest(http.MethodGet, "https://acct.blob.core.windows.net/runs/x?sig=secret", nil)
	_, err := tr.Do(req)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret")
	var urlErr *url.Error
	require.ErrorAs(t, err, &urlErr)
	require.Equal(t, "https://acct.blob.core.windows.net/runs/x", urlErr.URL)
}

type failing struct{}

func (failing) Do(req *http.Request) (*http.Response, error) {
	return nil, &url.Error{Op: "Get", URL: req.URL.String(), Err: errors.New("dial tcp: no such host")}
}
