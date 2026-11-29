package common

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadLocation(t *testing.T) {
	t.Run("CachesValidLocationPointer", func(t *testing.T) {
		loc1, err := LoadLocation("America/Chicago")
		require.NoError(t, err)
		require.NotNil(t, loc1)

		loc2, err := LoadLocation("America/Chicago")
		require.NoError(t, err)
		assert.Same(t, loc1, loc2)
	})

	t.Run("UTCReturnsTimeUTC", func(t *testing.T) {
		loc, err := LoadLocation("UTC")
		require.NoError(t, err)
		assert.Same(t, time.UTC, loc)
	})

	t.Run("EmptyLocalAndInvalidReturnError", func(t *testing.T) {
		loc, err := LoadLocation("")
		assert.ErrorIs(t, err, ErrEmptyTimezone)
		assert.Nil(t, loc)

		loc, err = LoadLocation("Local")
		assert.ErrorIs(t, err, ErrLocalTimezone)
		assert.Nil(t, loc)

		loc, err = LoadLocation("Invalid/Not_A_Timezone")
		assert.Error(t, err)
		assert.Nil(t, loc)
	})
}

func TestLoadLocationOr(t *testing.T) {
	t.Run("ValidReturnsLoadedLocation", func(t *testing.T) {
		loc := LoadLocationOr("America/New_York", time.UTC)
		require.NotNil(t, loc)
		assert.Equal(t, "America/New_York", loc.String())
	})

	t.Run("EmptyOrInvalidReturnsFallback", func(t *testing.T) {
		assert.Same(t, time.UTC, LoadLocationOr("", time.UTC))
		assert.Same(t, time.UTC, LoadLocationOr("Invalid/Not_A_Timezone", time.UTC))
		assert.Nil(t, LoadLocationOr("", nil))
		assert.Nil(t, LoadLocationOr("Invalid/Not_A_Timezone", nil))
	})
}
