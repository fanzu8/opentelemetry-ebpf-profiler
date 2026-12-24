package tracer

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRingBufferSizeForSamples(t *testing.T) {
	require.Equal(t, 1<<20, ringBufferSizeForSamples(99))
	require.Equal(t, 2<<20, ringBufferSizeForSamples(999))
	require.Equal(t, 4<<20, ringBufferSizeForSamples(2000))
	require.Equal(t, 4<<20, ringBufferSizeForSamples(10000))
	require.Equal(t, 1<<20, ringBufferSizeForSamples(0))
}
