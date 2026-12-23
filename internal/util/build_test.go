package util

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildID(t *testing.T) {
	first, err := BuildID()
	require.NoError(t, err)
	require.Len(t, first, 16)
	second, err := BuildID()
	require.NoError(t, err)
	require.Equal(t, first, second)
}
