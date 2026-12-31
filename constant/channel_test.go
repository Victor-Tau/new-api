package constant

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGetChannelBaseURLIsBoundsSafe(t *testing.T) {
	for _, id := range []int{36, 50, 52, 54, 55, 61} {
		assert.True(t, IsRetiredChannelType(id))
		assert.Empty(t, GetChannelBaseURL(id))
		assert.NotContains(t, ChannelTypeNames, id)
	}
	assert.Empty(t, GetChannelBaseURL(9999))
}
