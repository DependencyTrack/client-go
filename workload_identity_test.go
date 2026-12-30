package dtrack

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newWorkloadIdentityTestServer serves the endpoints needed by WithWorkloadIdentity.
// Assertions in the handler use assert rather than require, since they run outside the test's goroutine.
func newWorkloadIdentityTestServer(t *testing.T, handleExchange func(w http.ResponseWriter, subjectToken string)) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			assert.Empty(t, r.Header.Get("Authorization"))
			_, _ = fmt.Fprint(w, `{"version":"5.2.0"}`)
		case "/api/v2/oauth/token":
			assert.Empty(t, r.Header.Get("Authorization"))
			if !assert.NoError(t, r.ParseForm()) {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			assert.Equal(t, GrantTypeTokenExchange, r.PostForm.Get("grant_type"))
			assert.Equal(t, TokenTypeJWT, r.PostForm.Get("subject_token_type"))
			assert.Equal(t, "github-actions", r.PostForm.Get("workload_identity_provider"))
			assert.Equal(t, "ci-pipeline", r.PostForm.Get("service_account"))
			handleExchange(w, r.PostForm.Get("subject_token"))
		case "/api/v1/user/self":
			_, _ = fmt.Fprintf(w, `{"username":%q}`, r.Header.Get("Authorization"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

func TestWithWorkloadIdentity(t *testing.T) {
	t.Run("exchanges once and renews before expiry", func(t *testing.T) {
		var exchanges atomic.Int32
		server := newWorkloadIdentityTestServer(t, func(w http.ResponseWriter, subjectToken string) {
			assert.Equal(t, "platform-token", subjectToken)
			n := exchanges.Add(1)
			_, _ = fmt.Fprintf(w, `{"access_token":"session-%d","token_type":"Bearer","expires_in":100}`, n)
		})

		client, err := NewClient(server.URL, WithWorkloadIdentity("github-actions", "ci-pipeline", StaticSubjectToken("platform-token")))
		require.NoError(t, err)
		require.Zero(t, exchanges.Load())

		now := time.Now()
		transport := client.httpClient.Transport.(*workloadIdentityTransport)
		transport.now = func() time.Time { return now }

		for i := 0; i < 3; i++ {
			self, err := client.User.GetSelf(context.Background())
			require.NoError(t, err)
			require.Equal(t, "Bearer session-1", self.Username)
		}
		require.Equal(t, int32(1), exchanges.Load())

		// Sessions are renewed when 90% of their lifetime has passed.
		now = now.Add(91 * time.Second)
		self, err := client.User.GetSelf(context.Background())
		require.NoError(t, err)
		require.Equal(t, "Bearer session-2", self.Username)
		require.Equal(t, int32(2), exchanges.Load())
	})

	t.Run("concurrent requests share one exchange", func(t *testing.T) {
		var exchanges atomic.Int32
		release := make(chan struct{})
		server := newWorkloadIdentityTestServer(t, func(w http.ResponseWriter, _ string) {
			exchanges.Add(1)
			<-release
			_, _ = fmt.Fprint(w, `{"access_token":"session-1","token_type":"Bearer","expires_in":100}`)
		})
		// Registered after the server, so that it runs first and server.Close doesn't wait on a blocked exchange.
		var releaseOnce sync.Once
		releaseExchange := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(releaseExchange)

		client, err := NewClient(server.URL, WithWorkloadIdentity("github-actions", "ci-pipeline", StaticSubjectToken("platform-token")))
		require.NoError(t, err)

		const requests = 5
		usernames := make(chan string, requests)
		errs := make(chan error, requests)
		for i := 0; i < requests; i++ {
			go func() {
				self, err := client.User.GetSelf(context.Background())
				errs <- err
				usernames <- self.Username
			}()
		}
		require.Eventually(t, func() bool { return exchanges.Load() == 1 }, 5*time.Second, 10*time.Millisecond)

		// A request waiting for the exchange gives up when its own context is done.
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err = client.User.GetSelf(ctx)
		require.ErrorIs(t, err, context.DeadlineExceeded)

		releaseExchange()
		for i := 0; i < requests; i++ {
			require.NoError(t, <-errs)
			require.Equal(t, "Bearer session-1", <-usernames)
		}
		require.Equal(t, int32(1), exchanges.Load())
	})

	t.Run("refused exchange", func(t *testing.T) {
		server := newWorkloadIdentityTestServer(t, func(w http.ResponseWriter, _ string) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":"invalid_request"}`)
		})

		client, err := NewClient(server.URL, WithWorkloadIdentity("github-actions", "ci-pipeline", StaticSubjectToken("wrong-token")))
		require.NoError(t, err)

		_, err = client.User.GetSelf(context.Background())
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		require.Contains(t, apiErr.Message, "invalid_request")
	})
}

func TestWorkloadIdentityService(t *testing.T) {
	ctx := context.Background()
	client := setUpContainer(t, testContainerOptions{
		Version:     "5.2.2",
		UsePostgres: true,
		APIPermissions: []string{
			PermissionAccessManagement,
		},
	})

	const (
		providerName   = "test-provider"
		serviceAccount = "ci-pipeline"
		issuer         = "https://issuer.example.com"
		audience       = "https://dtrack.example.com"
	)

	signingKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	jwks, err := json.Marshal(map[string]any{
		"keys": []map[string]string{{
			"kty": "RSA",
			"kid": "test-key",
			"use": "sig",
			"alg": "RS256",
			"n":   base64.RawURLEncoding.EncodeToString(signingKey.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(signingKey.E)).Bytes()),
		}},
	})
	require.NoError(t, err)

	{
		req, err := client.newRequest(ctx, http.MethodPost, "api/v2/service-accounts", withBody(map[string]string{"name": serviceAccount}), withAcceptContentType(""))
		require.NoError(t, err)
		_, err = client.doRequest(req, nil)
		require.NoError(t, err)
	}
	{
		location, err := client.WorkloadIdentity.CreateProvider(ctx, CreateWorkloadIdentityProviderRequest{
			Name:     providerName,
			Type:     WorkloadIdentityProviderTypeOIDC,
			Issuer:   issuer,
			Audience: audience,
			JWKS:     jwks,
		})
		require.NoError(t, err)
		require.NotEmpty(t, location)
	}
	{
		provider, err := client.WorkloadIdentity.GetProvider(ctx, providerName)
		require.NoError(t, err)
		require.Equal(t, providerName, provider.Name)
		require.Equal(t, WorkloadIdentityProviderTypeOIDC, provider.Type)
		require.Equal(t, issuer, provider.Issuer)
		require.Equal(t, audience, provider.Audience)
		require.Equal(t, []string{"test-key"}, provider.JWKSKeyIDs)
		require.Empty(t, provider.JWKSURL)
		require.Equal(t, 3600, provider.SessionLifetimeSeconds)
		require.NotZero(t, provider.CreatedAt)
	}
	{
		sessionLifetime := 600
		err := client.WorkloadIdentity.UpdateProvider(ctx, providerName, UpdateWorkloadIdentityProviderRequest{
			SessionLifetimeSeconds: &sessionLifetime,
		})
		require.NoError(t, err)
	}
	{
		providers, err := client.WorkloadIdentity.ListProviders(ctx, ListWorkloadIdentityProvidersQuery{Filter: "test-"})
		require.NoError(t, err)
		require.Len(t, providers.Items, 1)
		require.Equal(t, uint64(1), providers.Total.Count)
		require.Equal(t, 600, providers.Items[0].SessionLifetimeSeconds)
	}

	bindingUUID, err := client.WorkloadIdentity.CreateBinding(ctx, serviceAccount, CreateWorkloadIdentityBindingRequest{
		ProviderName: providerName,
		Subject:      "repo:acme-inc/*",
		Condition:    `claims.ref == "refs/heads/main"`,
	})
	require.NoError(t, err)
	require.NotZero(t, bindingUUID)

	{
		bindings, err := client.WorkloadIdentity.ListBindings(ctx, serviceAccount, ListWorkloadIdentityBindingsQuery{})
		require.NoError(t, err)
		require.Len(t, bindings.Items, 1)
		require.Equal(t, bindingUUID, bindings.Items[0].UUID)
		require.Equal(t, providerName, bindings.Items[0].ProviderName)
		require.Equal(t, "repo:acme-inc/*", bindings.Items[0].Subject)
		require.Equal(t, `claims.ref == "refs/heads/main"`, bindings.Items[0].Condition)
		require.Nil(t, bindings.Items[0].LastUsedAt)
	}

	subjectToken := signTestJWT(t, signingKey, map[string]any{
		"iss": issuer,
		"aud": audience,
		"sub": "repo:acme-inc/app:ref:refs/heads/main",
		"ref": "refs/heads/main",
		"iat": time.Now().Unix(),
		"exp": time.Now().Add(5 * time.Minute).Unix(),
	})

	{
		res, err := client.WorkloadIdentity.ExchangeToken(ctx, TokenExchangeRequest{
			SubjectToken:             subjectToken,
			WorkloadIdentityProvider: providerName,
			ServiceAccount:           serviceAccount,
		})
		require.NoError(t, err)
		require.NotEmpty(t, res.AccessToken)
		require.Equal(t, "Bearer", res.TokenType)
		require.Equal(t, TokenTypeAccessToken, res.IssuedTokenType)
		require.Equal(t, 600, res.ExpiresIn)
	}
	{
		_, err := client.WorkloadIdentity.ExchangeToken(ctx, TokenExchangeRequest{
			SubjectToken:             subjectToken,
			WorkloadIdentityProvider: providerName,
			ServiceAccount:           "other-account",
		})
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	}
	{
		wifClient, err := NewClient(client.BaseURL().String(), WithWorkloadIdentity(providerName, serviceAccount, StaticSubjectToken(subjectToken)))
		require.NoError(t, err)

		self, err := wifClient.User.GetSelf(ctx)
		require.NoError(t, err)
		require.Equal(t, "svc:"+serviceAccount, self.Username)
	}
	{
		bindings, err := client.WorkloadIdentity.ListBindings(ctx, serviceAccount, ListWorkloadIdentityBindingsQuery{})
		require.NoError(t, err)
		require.Len(t, bindings.Items, 1)
		require.NotNil(t, bindings.Items[0].LastUsedAt)
	}
	{
		err := client.WorkloadIdentity.DeleteBinding(ctx, serviceAccount, bindingUUID)
		require.NoError(t, err)

		bindings, err := client.WorkloadIdentity.ListBindings(ctx, serviceAccount, ListWorkloadIdentityBindingsQuery{})
		require.NoError(t, err)
		require.Empty(t, bindings.Items)
	}
	{
		err := client.WorkloadIdentity.DeleteProvider(ctx, providerName)
		require.NoError(t, err)

		_, err = client.WorkloadIdentity.GetProvider(ctx, providerName)
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		require.Equal(t, http.StatusNotFound, apiErr.StatusCode)
	}
}

func signTestJWT(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()

	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "test-key"})
	require.NoError(t, err)
	payload, err := json.Marshal(claims)
	require.NoError(t, err)

	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	require.NoError(t, err)

	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
}
