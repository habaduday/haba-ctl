package api_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/application/api"
	"github.com/habaduday/haba-ctl/internal/application/api/gen"
	"github.com/habaduday/haba-ctl/internal/domain"
)

func TestSecurityHandler_HandleBearerAuth_ValidatesBearerToken(t *testing.T) {
	t.Parallel()

	t.Run("when_the_token_matches_then_the_request_is_accepted", func(t *testing.T) {
		t.Parallel()

		// Given
		handler := api.NewSecurityHandler(secretToken)
		ctx := context.Background()

		// When
		gotCtx, err := handler.HandleBearerAuth(ctx, gen.GetJobOperation, gen.BearerAuth{Token: secretToken})

		// Then
		require.NoError(t, err)
		assert.Equal(t, ctx, gotCtx)
	})

	t.Run("when_the_token_mismatches_then_unauthorized_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		handler := api.NewSecurityHandler(secretToken)

		// When
		_, err := handler.HandleBearerAuth(context.Background(), gen.GetJobOperation, gen.BearerAuth{Token: "wrong"})

		// Then
		require.ErrorIs(t, err, domain.ErrUnauthorized)
	})

	t.Run("when_the_token_is_empty_then_unauthorized_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		handler := api.NewSecurityHandler(secretToken)

		// When
		_, err := handler.HandleBearerAuth(context.Background(), gen.GetJobOperation, gen.BearerAuth{Token: ""})

		// Then
		require.ErrorIs(t, err, domain.ErrUnauthorized)
	})

	t.Run("when_the_configured_token_is_empty_then_every_token_is_rejected", func(t *testing.T) {
		t.Parallel()

		// Given
		handler := api.NewSecurityHandler("")

		// When
		_, err := handler.HandleBearerAuth(context.Background(), gen.GetJobOperation, gen.BearerAuth{Token: ""})

		// Then
		require.ErrorIs(t, err, domain.ErrUnauthorized)
	})
}
