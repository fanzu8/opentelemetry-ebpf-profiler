package tracer

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExtractCGLiteral(t *testing.T) {
	lit, ok := ExtractCGLiteral("pod6a96cb0b")
	require.True(t, ok)
	require.Equal(t, uint32(8), lit.Len)
	// Little-endian: "pod6a96" bytes p=0x70, o=0x6f, d=0x64, 6=0x36, a=0x61, 9=0x39, 6=0x36 -> 0x6336396136646f70
	require.Equal(t, uint64(0x6336396136646f70), lit.Value)

	lit2, ok2 := ExtractCGLiteral("*/kubepods/pod1234/*")
	require.True(t, ok2)
	// "pod1234" has length 7 > "kubepods"? both 7, best keeps first ("kubepods").
	require.Equal(t, uint32(8), lit2.Len) // kubepods is 8 chars

	_, ok3 := ExtractCGLiteral("*/ab/*")
	require.False(t, ok3, "segment 'ab' shorter than 3 bytes must fail-open (disable kernel prefilter)")

	_, ok4 := ExtractCGLiteral("*")
	require.False(t, ok4)
}
