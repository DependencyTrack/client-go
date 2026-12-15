package dtrack

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestServiceAccountsLifecycle(t *testing.T) {
	ctx := context.Background()
	name := "test-service-account"
	client := setUpContainer(t, testContainerOptions{
		Version: "v5-latest",
		APIPermissions: []string{
			PermissionAccessManagement,
		},
	})
	{
		location, err := client.ServiceAccounts.Create(ctx, CreateServiceAccountRequest{Name: name})
		require.NoError(t, err)
		require.NotZero(t, location)
	}
	{
		account, err := client.ServiceAccounts.Get(ctx, name)
		require.NoError(t, err)
		require.Equal(t, name, account.Name)
		require.Equal(t, "svc:"+name, account.Username)
		require.False(t, account.Suspended)
		require.Empty(t, account.Email)
	}
	{
		email := "svc@example.com"
		suspended := true
		err := client.ServiceAccounts.Update(ctx, name, UpdateServiceAccountRequest{Email: &email, Suspended: &suspended})
		require.NoError(t, err)

		account, err := client.ServiceAccounts.Get(ctx, name)
		require.NoError(t, err)
		require.Equal(t, email, account.Email)
		require.True(t, account.Suspended)

		suspended = false
		err = client.ServiceAccounts.Update(ctx, name, UpdateServiceAccountRequest{Suspended: &suspended})
		require.NoError(t, err)
	}
	{
		list, err := client.ServiceAccounts.List(ctx, ListServiceAccountsQuery{Filter: name})
		require.NoError(t, err)
		require.Len(t, list.Items, 1)
		require.Equal(t, name, list.Items[0].Name)
	}
	var publicID string
	{
		key, err := client.ServiceAccounts.CreateAPIKey(ctx, name, CreateServiceAccountAPIKeyRequest{Comment: "test-comment", ExpiresInDays: 10})
		require.NoError(t, err)
		require.NotEmpty(t, key.PublicID)
		require.NotEmpty(t, key.Key)
		require.NotZero(t, key.ExpiresAt)
		publicID = key.PublicID
	}
	{
		keys, err := client.ServiceAccounts.ListAPIKeys(ctx, name, ListServiceAccountAPIKeysQuery{})
		require.NoError(t, err)
		require.Len(t, keys.Items, 1)
		require.Equal(t, publicID, keys.Items[0].PublicID)
		require.Equal(t, "test-comment", keys.Items[0].Comment)
	}
	{
		err := client.ServiceAccounts.DeleteAPIKey(ctx, name, publicID)
		require.NoError(t, err)

		keys, err := client.ServiceAccounts.ListAPIKeys(ctx, name, ListServiceAccountAPIKeysQuery{})
		require.NoError(t, err)
		require.Empty(t, keys.Items)
	}
	{
		err := client.ServiceAccounts.Delete(ctx, name)
		require.NoError(t, err)

		_, err = client.ServiceAccounts.Get(ctx, name)
		require.Error(t, err)
	}
}
