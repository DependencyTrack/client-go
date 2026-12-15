package dtrack

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/google/uuid"
)

const serviceAccountsMinVersion = "5.2.0"

type ServiceAccountsService struct {
	client *Client
}

type ServiceAccount struct {
	Name      string `json:"name"`
	Username  string `json:"username"`
	Email     string `json:"email,omitempty"`
	Suspended bool   `json:"suspended"`
}

type ServiceAccountTeam struct {
	UUID uuid.UUID `json:"uuid"`
	Name string    `json:"name"`
}

type ServiceAccountDetails struct {
	ServiceAccount
	Teams       []ServiceAccountTeam `json:"teams"`
	Permissions []string             `json:"permissions"`
}

type CreateServiceAccountRequest struct {
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
}

// UpdateServiceAccountRequest omits unset fields. Set Email to a pointer to an empty string to remove the email address.
type UpdateServiceAccountRequest struct {
	Email     *string `json:"email,omitempty"`
	Suspended *bool   `json:"suspended,omitempty"`
}

type ListServiceAccountsQuery struct {
	Filter    string
	PageToken string
	Limit     uint32
}

type ListServiceAccountsResponse struct {
	Items         []ServiceAccount `json:"items"`
	Total         TotalCount       `json:"total"`
	NextPageToken string           `json:"next_page_token,omitempty"`
}

type ServiceAccountAPIKey struct {
	PublicID   string  `json:"public_id"`
	Comment    string  `json:"comment,omitempty"`
	CreatedAt  *uint64 `json:"created_at,omitempty"`
	LastUsedAt *uint64 `json:"last_used_at,omitempty"`
	ExpiresAt  *uint64 `json:"expires_at,omitempty"`
}

type ListServiceAccountAPIKeysQuery struct {
	PageToken string
	Limit     uint32
}

type ListServiceAccountAPIKeysResponse struct {
	Items         []ServiceAccountAPIKey `json:"items"`
	Total         TotalCount             `json:"total"`
	NextPageToken string                 `json:"next_page_token,omitempty"`
}

type CreateServiceAccountAPIKeyRequest struct {
	Comment       string `json:"comment,omitempty"`
	ExpiresInDays int32  `json:"expires_in_days,omitempty"`
}

type CreateServiceAccountAPIKeyResponse struct {
	PublicID  string `json:"public_id"`
	Key       string `json:"key"`
	ExpiresAt uint64 `json:"expires_at"`
}

func serviceAccountPath(name string) string {
	return "api/v2/service-accounts/" + url.PathEscape(name)
}

func pageParams(filter, pageToken string, limit uint32) map[string]string {
	params := map[string]string{}
	if len(filter) > 0 {
		params["q"] = filter
	}
	if len(pageToken) > 0 {
		params["page_token"] = pageToken
	}
	if limit > 0 {
		params["limit"] = strconv.Itoa(int(limit))
	}
	return params
}

func (s ServiceAccountsService) List(ctx context.Context, query ListServiceAccountsQuery) (r ListServiceAccountsResponse, err error) {
	err = s.client.assertServerVersionAtLeast(serviceAccountsMinVersion)
	if err != nil {
		return
	}

	req, err := s.client.newRequest(ctx, http.MethodGet, "api/v2/service-accounts",
		withParams(pageParams(query.Filter, query.PageToken, query.Limit)))
	if err != nil {
		return
	}

	_, err = s.client.doRequest(req, &r)
	return
}

// Create creates a service account and returns the URL of the created resource.
func (s ServiceAccountsService) Create(ctx context.Context, account CreateServiceAccountRequest) (location string, err error) {
	err = s.client.assertServerVersionAtLeast(serviceAccountsMinVersion)
	if err != nil {
		return
	}

	req, err := s.client.newRequest(ctx, http.MethodPost, "api/v2/service-accounts", withBody(account), withAcceptContentType(""))
	if err != nil {
		return
	}

	res, err := s.client.doRequest(req, nil)
	if err != nil {
		return
	}

	location = res.Header.Get("Location")
	return
}

// Get returns the service account with the given name, which excludes the "svc:" prefix.
func (s ServiceAccountsService) Get(ctx context.Context, name string) (account ServiceAccountDetails, err error) {
	err = s.client.assertServerVersionAtLeast(serviceAccountsMinVersion)
	if err != nil {
		return
	}

	req, err := s.client.newRequest(ctx, http.MethodGet, serviceAccountPath(name))
	if err != nil {
		return
	}

	_, err = s.client.doRequest(req, &account)
	return
}

func (s ServiceAccountsService) Update(ctx context.Context, name string, account UpdateServiceAccountRequest) (err error) {
	err = s.client.assertServerVersionAtLeast(serviceAccountsMinVersion)
	if err != nil {
		return
	}

	req, err := s.client.newRequest(ctx, http.MethodPatch, serviceAccountPath(name), withBody(account), withAcceptContentType(""))
	if err != nil {
		return
	}

	_, err = s.client.doRequest(req, nil)
	return
}

func (s ServiceAccountsService) Delete(ctx context.Context, name string) (err error) {
	err = s.client.assertServerVersionAtLeast(serviceAccountsMinVersion)
	if err != nil {
		return
	}

	req, err := s.client.newRequest(ctx, http.MethodDelete, serviceAccountPath(name), withAcceptContentType(""))
	if err != nil {
		return
	}

	_, err = s.client.doRequest(req, nil)
	return
}

func (s ServiceAccountsService) ListAPIKeys(ctx context.Context, name string, query ListServiceAccountAPIKeysQuery) (r ListServiceAccountAPIKeysResponse, err error) {
	err = s.client.assertServerVersionAtLeast(serviceAccountsMinVersion)
	if err != nil {
		return
	}

	req, err := s.client.newRequest(ctx, http.MethodGet, serviceAccountPath(name)+"/api-keys",
		withParams(pageParams("", query.PageToken, query.Limit)))
	if err != nil {
		return
	}

	_, err = s.client.doRequest(req, &r)
	return
}

// CreateAPIKey creates an API key. The plain text key is only returned by this call.
func (s ServiceAccountsService) CreateAPIKey(ctx context.Context, name string, key CreateServiceAccountAPIKeyRequest) (r CreateServiceAccountAPIKeyResponse, err error) {
	err = s.client.assertServerVersionAtLeast(serviceAccountsMinVersion)
	if err != nil {
		return
	}

	req, err := s.client.newRequest(ctx, http.MethodPost, serviceAccountPath(name)+"/api-keys", withBody(key))
	if err != nil {
		return
	}

	_, err = s.client.doRequest(req, &r)
	return
}

func (s ServiceAccountsService) DeleteAPIKey(ctx context.Context, name, publicID string) (err error) {
	err = s.client.assertServerVersionAtLeast(serviceAccountsMinVersion)
	if err != nil {
		return
	}

	req, err := s.client.newRequest(ctx, http.MethodDelete, serviceAccountPath(name)+"/api-keys/"+url.PathEscape(publicID), withAcceptContentType(""))
	if err != nil {
		return
	}

	_, err = s.client.doRequest(req, nil)
	return
}
