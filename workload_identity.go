package dtrack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	GrantTypeTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"

	TokenTypeJWT         = "urn:ietf:params:oauth:token-type:jwt"
	TokenTypeIDToken     = "urn:ietf:params:oauth:token-type:id_token"
	TokenTypeAccessToken = "urn:ietf:params:oauth:token-type:access_token"
)

// WorkloadIdentityService provides access to workload identity federation,
// which lets workloads exchange a token issued by their own platform
// (e.g. GitHub Actions, GitLab CI, Kubernetes, SPIFFE) for a Dependency-Track session.
//
// Requires Dependency-Track 5.2.0 or later.
type WorkloadIdentityService struct {
	client *Client
}

type WorkloadIdentityProviderType string

const (
	WorkloadIdentityProviderTypeOIDC   WorkloadIdentityProviderType = "OIDC"
	WorkloadIdentityProviderTypeSPIFFE WorkloadIdentityProviderType = "SPIFFE"
)

type WorkloadIdentityProvider struct {
	Name                   string                       `json:"name"`
	Type                   WorkloadIdentityProviderType `json:"type"`
	Issuer                 string                       `json:"issuer"`
	Audience               string                       `json:"audience"`
	JWKSURL                string                       `json:"jwks_url,omitempty"`
	JWKSKeyIDs             []string                     `json:"jwks_key_ids,omitempty"`
	SessionLifetimeSeconds int                          `json:"session_lifetime_seconds"`
	CreatedAt              uint64                       `json:"created_at"`
}

type ListWorkloadIdentityProvidersQuery struct {
	Filter    string
	PageToken string
	Limit     uint32
}

type ListWorkloadIdentityProvidersResponse struct {
	Items         []WorkloadIdentityProvider `json:"items"`
	Total         TotalCount                 `json:"total"`
	NextPageToken string                     `json:"next_page_token,omitempty"`
}

// CreateWorkloadIdentityProviderRequest describes a new workload identity provider.
//
// For OIDC providers, omit both JWKSURL and JWKS to have the server discover the keys
// from the issuer's OpenID Connect configuration. JWKS holds an inline RFC 7517 JSON Web Key Set,
// for issuers the server cannot reach.
type CreateWorkloadIdentityProviderRequest struct {
	Name                   string                       `json:"name"`
	Type                   WorkloadIdentityProviderType `json:"type"`
	Issuer                 string                       `json:"issuer"`
	Audience               string                       `json:"audience"`
	JWKSURL                string                       `json:"jwks_url,omitempty"`
	JWKS                   json.RawMessage              `json:"jwks,omitempty"`
	SessionLifetimeSeconds int                          `json:"session_lifetime_seconds,omitempty"`
}

// UpdateWorkloadIdentityProviderRequest describes changes to a workload identity provider.
// Only non-nil fields are changed.
type UpdateWorkloadIdentityProviderRequest struct {
	Issuer                 *string         `json:"issuer,omitempty"`
	Audience               *string         `json:"audience,omitempty"`
	JWKSURL                *string         `json:"jwks_url,omitempty"`
	JWKS                   json.RawMessage `json:"jwks,omitempty"`
	SessionLifetimeSeconds *int            `json:"session_lifetime_seconds,omitempty"`
}

type WorkloadIdentityBinding struct {
	UUID         uuid.UUID `json:"uuid"`
	ProviderName string    `json:"provider_name"`
	Subject      string    `json:"subject"`
	Condition    string    `json:"condition,omitempty"`
	CreatedAt    uint64    `json:"created_at"`
	LastUsedAt   *uint64   `json:"last_used_at,omitempty"`
}

type ListWorkloadIdentityBindingsQuery struct {
	PageToken string
	Limit     uint32
}

type ListWorkloadIdentityBindingsResponse struct {
	Items         []WorkloadIdentityBinding `json:"items"`
	Total         TotalCount                `json:"total"`
	NextPageToken string                    `json:"next_page_token,omitempty"`
}

// CreateWorkloadIdentityBindingRequest binds a subject of a workload identity provider to a service account.
//
// A trailing "*" in Subject makes it a prefix match, e.g. "repo:acme-inc/*".
// Condition is an optional CEL expression over the token's claims, e.g. `claims.ref == "refs/heads/main"`.
type CreateWorkloadIdentityBindingRequest struct {
	ProviderName string `json:"provider_name"`
	Subject      string `json:"subject"`
	Condition    string `json:"condition,omitempty"`
}

type TokenExchangeRequest struct {
	// SubjectToken is the token issued by the workload's platform.
	SubjectToken string
	// SubjectTokenType defaults to TokenTypeJWT.
	SubjectTokenType string
	// WorkloadIdentityProvider is the name of the provider that issued SubjectToken.
	WorkloadIdentityProvider string
	// ServiceAccount is the name of the service account to act as, without the "svc:" prefix.
	ServiceAccount string
}

type TokenExchangeResponse struct {
	AccessToken     string `json:"access_token"`
	IssuedTokenType string `json:"issued_token_type"`
	TokenType       string `json:"token_type"`
	ExpiresIn       int    `json:"expires_in"`
}

// ExchangeToken exchanges a token issued by a workload's platform for a Dependency-Track
// access token, as per RFC 8693. The returned access token can be used with WithBearerToken.
//
// The request is not authenticated.
func (ws WorkloadIdentityService) ExchangeToken(ctx context.Context, exchangeReq TokenExchangeRequest) (r TokenExchangeResponse, err error) {
	err = ws.client.assertServerVersionAtLeast("5.2.0")
	if err != nil {
		return
	}

	subjectTokenType := exchangeReq.SubjectTokenType
	if subjectTokenType == "" {
		subjectTokenType = TokenTypeJWT
	}

	body := url.Values{}
	body.Set("grant_type", GrantTypeTokenExchange)
	body.Set("subject_token", exchangeReq.SubjectToken)
	body.Set("subject_token_type", subjectTokenType)
	if exchangeReq.WorkloadIdentityProvider != "" {
		body.Set("workload_identity_provider", exchangeReq.WorkloadIdentityProvider)
	}
	if exchangeReq.ServiceAccount != "" {
		body.Set("service_account", exchangeReq.ServiceAccount)
	}

	req, err := ws.client.newRequest(ctx, http.MethodPost, "api/v2/oauth/token", withoutAuth(), withBody(body))
	if err != nil {
		return
	}

	_, err = ws.client.doRequest(req, &r)
	return
}

func (ws WorkloadIdentityService) ListProviders(ctx context.Context, query ListWorkloadIdentityProvidersQuery) (r ListWorkloadIdentityProvidersResponse, err error) {
	err = ws.client.assertServerVersionAtLeast("5.2.0")
	if err != nil {
		return
	}

	params := map[string]string{}
	if len(query.Filter) > 0 {
		params["q"] = query.Filter
	}
	if len(query.PageToken) > 0 {
		params["page_token"] = query.PageToken
	}
	if query.Limit > 0 {
		params["limit"] = strconv.Itoa(int(query.Limit))
	}

	req, err := ws.client.newRequest(ctx, http.MethodGet, "api/v2/workload-identity-providers", withParams(params))
	if err != nil {
		return
	}

	_, err = ws.client.doRequest(req, &r)
	return
}

// CreateProvider creates a workload identity provider, and returns the URL of the created provider.
func (ws WorkloadIdentityService) CreateProvider(ctx context.Context, provider CreateWorkloadIdentityProviderRequest) (url string, err error) {
	err = ws.client.assertServerVersionAtLeast("5.2.0")
	if err != nil {
		return
	}

	req, err := ws.client.newRequest(ctx, http.MethodPost, "api/v2/workload-identity-providers", withBody(provider), withAcceptContentType(""))
	if err != nil {
		return
	}

	res, err := ws.client.doRequest(req, nil)
	if err != nil {
		return
	}

	url = res.Header.Get("Location")
	return
}

func (ws WorkloadIdentityService) GetProvider(ctx context.Context, name string) (p WorkloadIdentityProvider, err error) {
	err = ws.client.assertServerVersionAtLeast("5.2.0")
	if err != nil {
		return
	}

	req, err := ws.client.newRequest(ctx, http.MethodGet, workloadIdentityProviderPath(name))
	if err != nil {
		return
	}

	_, err = ws.client.doRequest(req, &p)
	return
}

func (ws WorkloadIdentityService) UpdateProvider(ctx context.Context, name string, provider UpdateWorkloadIdentityProviderRequest) (err error) {
	err = ws.client.assertServerVersionAtLeast("5.2.0")
	if err != nil {
		return
	}

	req, err := ws.client.newRequest(ctx, http.MethodPatch, workloadIdentityProviderPath(name), withBody(provider), withAcceptContentType(""))
	if err != nil {
		return
	}

	_, err = ws.client.doRequest(req, nil)
	return
}

// DeleteProvider deletes a workload identity provider, along with all of its bindings.
func (ws WorkloadIdentityService) DeleteProvider(ctx context.Context, name string) (err error) {
	err = ws.client.assertServerVersionAtLeast("5.2.0")
	if err != nil {
		return
	}

	req, err := ws.client.newRequest(ctx, http.MethodDelete, workloadIdentityProviderPath(name), withAcceptContentType(""))
	if err != nil {
		return
	}

	_, err = ws.client.doRequest(req, nil)
	return
}

// ListBindings lists the workload identity bindings of a service account.
// serviceAccount is the name of the service account, without the "svc:" prefix.
func (ws WorkloadIdentityService) ListBindings(ctx context.Context, serviceAccount string, query ListWorkloadIdentityBindingsQuery) (r ListWorkloadIdentityBindingsResponse, err error) {
	err = ws.client.assertServerVersionAtLeast("5.2.0")
	if err != nil {
		return
	}

	params := map[string]string{}
	if len(query.PageToken) > 0 {
		params["page_token"] = query.PageToken
	}
	if query.Limit > 0 {
		params["limit"] = strconv.Itoa(int(query.Limit))
	}

	req, err := ws.client.newRequest(ctx, http.MethodGet, workloadIdentityBindingsPath(serviceAccount), withParams(params))
	if err != nil {
		return
	}

	_, err = ws.client.doRequest(req, &r)
	return
}

// CreateBinding creates a workload identity binding for a service account, and returns its UUID.
// serviceAccount is the name of the service account, without the "svc:" prefix.
func (ws WorkloadIdentityService) CreateBinding(ctx context.Context, serviceAccount string, binding CreateWorkloadIdentityBindingRequest) (bindingUUID uuid.UUID, err error) {
	err = ws.client.assertServerVersionAtLeast("5.2.0")
	if err != nil {
		return
	}

	req, err := ws.client.newRequest(ctx, http.MethodPost, workloadIdentityBindingsPath(serviceAccount), withBody(binding))
	if err != nil {
		return
	}

	var res struct {
		UUID uuid.UUID `json:"uuid"`
	}
	_, err = ws.client.doRequest(req, &res)
	bindingUUID = res.UUID
	return
}

// DeleteBinding deletes a workload identity binding of a service account.
// serviceAccount is the name of the service account, without the "svc:" prefix.
func (ws WorkloadIdentityService) DeleteBinding(ctx context.Context, serviceAccount string, bindingUUID uuid.UUID) (err error) {
	err = ws.client.assertServerVersionAtLeast("5.2.0")
	if err != nil {
		return
	}

	path := fmt.Sprintf("%s/%s", workloadIdentityBindingsPath(serviceAccount), bindingUUID.String())
	req, err := ws.client.newRequest(ctx, http.MethodDelete, path, withAcceptContentType(""))
	if err != nil {
		return
	}

	_, err = ws.client.doRequest(req, nil)
	return
}

func workloadIdentityProviderPath(name string) string {
	return fmt.Sprintf("api/v2/workload-identity-providers/%s", url.PathEscape(name))
}

func workloadIdentityBindingsPath(serviceAccount string) string {
	return fmt.Sprintf("api/v2/service-accounts/%s/workload-identity-bindings", url.PathEscape(serviceAccount))
}

// SubjectTokenSource provides the token issued by a workload's platform,
// which is exchanged for a Dependency-Track access token.
type SubjectTokenSource func(ctx context.Context) (string, error)

// StaticSubjectToken returns a SubjectTokenSource that always provides the given token.
func StaticSubjectToken(token string) SubjectTokenSource {
	return func(context.Context) (string, error) {
		return token, nil
	}
}

// SubjectTokenFromFile returns a SubjectTokenSource that reads the token from a file,
// such as a Kubernetes projected service account token.
// The file is read on every exchange, so that rotated tokens are picked up.
func SubjectTokenFromFile(path string) SubjectTokenSource {
	return func(context.Context) (string, error) {
		content, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(content)), nil
	}
}

// WithWorkloadIdentity authenticates the client through workload identity federation.
//
// The subject token provided by tokenSource is exchanged for a Dependency-Track access token
// before the first authenticated request. The access token is reused for subsequent requests,
// and exchanged again shortly before it expires.
//
// provider is the name of the workload identity provider, and serviceAccount the name of
// the service account to act as, without the "svc:" prefix.
//
// Requires Dependency-Track 5.2.0 or later.
func WithWorkloadIdentity(provider, serviceAccount string, tokenSource SubjectTokenSource) ClientOption {
	return func(c *Client) error {
		if provider == "" {
			return errors.New("no workload identity provider provided")
		}
		if serviceAccount == "" {
			return errors.New("no service account provided")
		}
		if tokenSource == nil {
			return errors.New("no subject token source provided")
		}

		currentTransport := c.httpClient.Transport
		if currentTransport == nil {
			currentTransport = http.DefaultTransport
		}

		c.httpClient.Transport = &workloadIdentityTransport{
			client:         c,
			provider:       provider,
			serviceAccount: serviceAccount,
			tokenSource:    tokenSource,
			transport:      currentTransport,
			now:            time.Now,
		}

		return nil
	}
}

type workloadIdentityTransport struct {
	client         *Client
	provider       string
	serviceAccount string
	tokenSource    SubjectTokenSource
	transport      http.RoundTripper
	now            func() time.Time

	mutex       sync.Mutex
	accessToken string
	expiresAt   time.Time
	exchange    *pendingTokenExchange
}

type pendingTokenExchange struct {
	done        chan struct{}
	accessToken string
	err         error
}

func (t *workloadIdentityTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	unauthenticated, ok := req.Context().Value(contextKeyNoAuth).(bool)
	if ok && unauthenticated {
		return t.transport.RoundTrip(req)
	}

	accessToken, err := t.getAccessToken(req.Context())
	if err != nil {
		return nil, fmt.Errorf("failed to exchange workload identity token: %w", err)
	}

	return authHeaderTransport{
		name:      "Authorization",
		value:     fmt.Sprintf("Bearer %s", accessToken),
		transport: t.transport,
	}.RoundTrip(req)
}

// getAccessToken returns the cached access token, or waits for it to be exchanged.
// Concurrent callers share a single exchange, and each stops waiting when its own context is done.
func (t *workloadIdentityTransport) getAccessToken(ctx context.Context) (string, error) {
	t.mutex.Lock()
	if t.accessToken != "" && t.now().Before(t.expiresAt) {
		accessToken := t.accessToken
		t.mutex.Unlock()
		return accessToken, nil
	}

	exchange := t.exchange
	if exchange == nil {
		exchange = &pendingTokenExchange{done: make(chan struct{})}
		t.exchange = exchange
		// Detached from the caller's cancellation, so that a cancelled caller doesn't fail the others waiting.
		// The exchange is still bounded by the HTTP client's timeout.
		go t.runExchange(detachedContext{ctx}, exchange)
	}
	t.mutex.Unlock()

	select {
	case <-exchange.done:
		return exchange.accessToken, exchange.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (t *workloadIdentityTransport) runExchange(ctx context.Context, exchange *pendingTokenExchange) {
	accessToken, expiresAt, err := t.exchangeToken(ctx)

	t.mutex.Lock()
	if err == nil {
		t.accessToken = accessToken
		t.expiresAt = expiresAt
	}
	t.exchange = nil
	t.mutex.Unlock()

	exchange.accessToken = accessToken
	exchange.err = err
	close(exchange.done)
}

func (t *workloadIdentityTransport) exchangeToken(ctx context.Context) (string, time.Time, error) {
	subjectToken, err := t.tokenSource(ctx)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("failed to obtain subject token: %w", err)
	}

	// The exchange request is unauthenticated, so it passes through this transport without recursing.
	res, err := t.client.WorkloadIdentity.ExchangeToken(ctx, TokenExchangeRequest{
		SubjectToken:             subjectToken,
		WorkloadIdentityProvider: t.provider,
		ServiceAccount:           t.serviceAccount,
	})
	if err != nil {
		return "", time.Time{}, err
	}
	if res.AccessToken == "" {
		return "", time.Time{}, errors.New("no access token received")
	}

	// Renew ahead of expiry, so that in-flight requests don't race the session's end.
	lifetime := time.Duration(res.ExpiresIn) * time.Second
	return res.AccessToken, t.now().Add(lifetime - lifetime/10), nil
}

// detachedContext keeps the values of its parent, but not its deadline or cancellation.
type detachedContext struct {
	context.Context
}

func (detachedContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (detachedContext) Done() <-chan struct{}       { return nil }
func (detachedContext) Err() error                  { return nil }
