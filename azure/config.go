package azure

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"

	"github.com/flyteorg/stow"
)

// ConfigAccount should be the name of your storage account in the Azure portal
// ConfigKey should be an access key
// ConfigDomainSuffix the domain suffix to use for storage account communication. The default is the Azure Public cloud
// ConfigUploadConcurrency the upload concurrency to use when uploading. Default is 4.
// ConfigBaseUrlDepreciated Kept for backwards compatability, use ConfigDomainSuffix instead
//
// In place of a key, a location can use credentials obtained elsewhere (for example through
// workload identity federation), used as given and never refreshed: build the location again
// before they expire.
// ConfigSAS is a SAS query string for one container (a service SAS or a user delegation SAS). The
// location can then only open that container: it is opened without listing the account's
// containers, and presigned URLs reuse the SAS itself, so they expire with it and carry its
// permissions.
// ConfigToken is a Microsoft Entra access token for Azure Storage (audience
// https://storage.azure.com/). Presigning uses a user delegation key, which needs the identity to
// be allowed to get one (Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey).
// ConfigTokenExpiry is when ConfigToken expires (RFC 3339), optional.
const (
	ConfigAccount            = "account"
	ConfigKey                = "key"
	ConfigSAS                = "sas"
	ConfigToken              = "token"
	ConfigTokenExpiry        = "token_expiry"
	ConfigDomainSuffix       = "domain_suffix"
	ConfigUploadConcurrency  = "upload_concurrency"
	ConfigBaseUrlDepreciated = "base_url"
)

// Removed configuration values, will cause failures if used.
const (
	ConfigUseHttpsRemoved   = "use_https"
	ConfigApiVersionRemoved = "api_version"
)

var removedConfigKeys = []string{ConfigUseHttpsRemoved, ConfigApiVersionRemoved}

// Kind is the kind of Location this package provides.
const Kind = "azure"

// defaultDomainSuffix is the domain suffix for the Azure Public Cloud
const defaultDomainSuffix = "core.windows.net"

// defaultUploadConcurrency is the default upload concurrency
const defaultUploadConcurrency = 4

func init() {
	validatefn := func(config stow.Config) error {
		_, ok := config.Config(ConfigAccount)
		if !ok {
			return errors.New("missing account id")
		}
		for _, removedConfigKey := range removedConfigKeys {
			_, ok = config.Config(removedConfigKey)
			if ok {
				return fmt.Errorf("removed config option used [%s]", removedConfigKey)
			}
		}
		return nil
	}
	makefn := func(config stow.Config) (stow.Location, error) {
		acctName, ok := config.Config(ConfigAccount)
		if !ok {
			return nil, errors.New("missing account id")
		}

		var uploadConcurrency int
		var err error
		uploadConcurrencyStr, ok := config.Config(ConfigUploadConcurrency)
		if !ok || len(uploadConcurrencyStr) == 0 {
			uploadConcurrency = defaultUploadConcurrency
		} else {
			uploadConcurrency, err = strconv.Atoi(uploadConcurrencyStr)
			if err != nil {
				return nil, fmt.Errorf("invalid upload concurrency [%v]", uploadConcurrency)
			}
		}
		l := &location{
			accountName:       acctName,
			uploadConcurrency: uploadConcurrency,
		}

		l.client, l.preSigner, err = makeAccountClient(config)
		if err != nil {
			return nil, err
		}

		// A container SAS cannot list the account's containers, and a token may be allowed only one
		// container: both open containers directly instead of finding them by listing.
		if sasQuery, ok := config.Config(ConfigSAS); ok && sasQuery != "" {
			l.sasQuery = strings.TrimPrefix(sasQuery, "?")
			return l, nil
		}
		if token, ok := config.Config(ConfigToken); ok && token != "" {
			l.directContainers = true
			return l, nil
		}

		// test the connection
		_, _, err = l.Containers("", stow.CursorStart, 1)
		if err != nil {
			return nil, err
		}

		return l, nil
	}
	kindfn := func(u *url.URL) bool {
		return u.Scheme == Kind
	}
	stow.Register(Kind, makefn, kindfn, validatefn)
}

// makeAccountClient is a factory function for producing client instances
func makeAccountClient(cfg stow.Config) (*azblob.Client, RequestPreSigner, error) {
	accountName, ok := cfg.Config(ConfigAccount)
	if !ok {
		return nil, nil, errors.New("missing account id")
	}

	domainSuffix := resolveAzureDomainSuffix(cfg)
	serviceUrl := fmt.Sprintf("https://%s.blob.%s", accountName, domainSuffix)
	clientOptions := &azblob.ClientOptions{
		ClientOptions: policy.ClientOptions{
			Transport: http.DefaultClient,
		},
	}

	key, ok := cfg.Config(ConfigKey)
	if ok && key != "" {
		return newSharedKeyClient(accountName, key, serviceUrl, clientOptions)
	}

	if sasQuery, ok := cfg.Config(ConfigSAS); ok && sasQuery != "" {
		return newSASClient(sasQuery, serviceUrl, clientOptions)
	}

	if token, ok := cfg.Config(ConfigToken); ok && token != "" {
		expiry := time.Time{}
		if e, ok := cfg.Config(ConfigTokenExpiry); ok && e != "" {
			var err error
			if expiry, err = time.Parse(time.RFC3339, e); err != nil {
				return nil, nil, fmt.Errorf("token expiry is not RFC 3339: %w", err)
			}
		}

		return newTokenClient(staticToken{token: azcore.AccessToken{Token: token, ExpiresOn: expiry}}, serviceUrl, clientOptions)
	}

	return newDefaultAzureIdentityClient(serviceUrl, clientOptions)
}

// newSASClient creates client objects for one container's SAS: requests carry the SAS, and a
// presigned URL is the blob's URL with the same SAS.
func newSASClient(sasQuery, serviceUrl string, options *azblob.ClientOptions) (*azblob.Client, RequestPreSigner, error) {
	sasQuery = strings.TrimPrefix(sasQuery, "?")
	params, err := url.ParseQuery(sasQuery)
	if err != nil {
		return nil, nil, fmt.Errorf("parse SAS: %w", err)
	}

	// A failed request's *url.Error names the full URL, SAS included: strip it before the error
	// leaves the transport, since callers log errors.
	opts := *options
	opts.Transport = redactingTransport{next: options.Transport}
	client, err := azblob.NewClientWithNoCredential(serviceUrl+"/?"+sasQuery, &opts)
	if err != nil {
		return nil, nil, err
	}

	qp := sas.NewQueryParameters(params, true)
	return client, func(context.Context, sas.BlobSignatureValues) (sas.QueryParameters, error) {
		return qp, nil
	}, nil
}

// redactingTransport sends requests through next and removes the query (a SAS) from the URL of a
// *url.Error it returns.
type redactingTransport struct {
	next policy.Transporter
}

func (t redactingTransport) Do(req *http.Request) (*http.Response, error) {
	resp, err := t.next.Do(req)
	var urlErr *url.Error
	if err != nil && errors.As(err, &urlErr) {
		redacted := *urlErr
		if u, perr := url.Parse(urlErr.URL); perr == nil {
			u.RawQuery, u.ForceQuery = "", false
			redacted.URL = u.String()
		} else {
			redacted.URL = "<redacted>"
		}
		return resp, &redacted
	}

	return resp, err
}

// newTokenClient creates client objects for an Entra token used as given.
func newTokenClient(cred azcore.TokenCredential, serviceUrl string, options *azblob.ClientOptions) (*azblob.Client, RequestPreSigner, error) {
	client, err := azblob.NewClient(serviceUrl, cred, options)
	if err != nil {
		return nil, nil, err
	}

	preSigner, err := NewDelegatedKeyPreSigner(client.ServiceClient())
	return client, preSigner, err
}

// staticToken is an azcore.TokenCredential that returns one token, never refreshed.
type staticToken struct {
	token azcore.AccessToken
}

func (s staticToken) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return s.token, nil
}

// newSharedKeyClient creates client objects for working with a storage account
// using shared keys.
func newSharedKeyClient(accountName, key, serviceUrl string, options *azblob.ClientOptions) (*azblob.Client, RequestPreSigner, error) {
	sharedKeyCred, err := azblob.NewSharedKeyCredential(accountName, key)
	if err != nil {
		return nil, nil, err
	}
	client, err := azblob.NewClientWithSharedKeyCredential(
		serviceUrl,
		sharedKeyCred,
		options)
	if err != nil {
		return nil, nil, err
	}
	preSigner, err := NewSharedKeyRequestPreSigner(accountName, key)
	if err != nil {
		return nil, nil, err
	}
	return client, preSigner, nil
}

// newDefaultAzureIdentityClient creates client objects for working with a storage
// account using Azure AD auth, resolved using the default Azure credential chain.
func newDefaultAzureIdentityClient(serviceUrl string, options *azblob.ClientOptions) (*azblob.Client, RequestPreSigner, error) {
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	if err != nil {
		return nil, nil, err
	}
	client, err := azblob.NewClient(serviceUrl, cred, options)
	if err != nil {
		return nil, nil, err
	}
	preSigner, err := NewDelegatedKeyPreSigner(client.ServiceClient())
	return client, preSigner, nil
}

// resolveAzureDomainSuffix returns the Azure domain suffix to use
func resolveAzureDomainSuffix(cfg stow.Config) string {
	domainSuffix, ok := cfg.Config(ConfigDomainSuffix)
	if ok && domainSuffix != "" {
		return domainSuffix
	}

	domainSuffix, ok = cfg.Config(ConfigBaseUrlDepreciated)
	if ok && domainSuffix != "" {
		return domainSuffix
	}
	return defaultDomainSuffix
}
