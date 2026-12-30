package model

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSharedRelayConcurrentCaptureGrantsOneSettlement(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&SharedRelayAttempt{}))
	attempt := SharedRelayAttempt{AttemptID: uuid.NewString(), RequestID: "request", PlanID: uuid.NewString(),
		SettlementID: uuid.NewString(), Domain: domain.Retail, State: RelayAwaiting}
	require.NoError(t, db.Create(&attempt).Error)
	var claims atomic.Int32
	var wg sync.WaitGroup
	const receipt = `{"status":"completed","usage":12}`
	for range 6 {
		wg.Go(func() {
			fresh, err := CaptureRelayReceipt(db, attempt.AttemptID, receipt)
			assert.NoError(t, err)
			if fresh {
				claims.Add(1)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, claims.Load())
	_, err := CaptureRelayReceipt(db, attempt.AttemptID, `{"status":"declined"}`)
	require.Error(t, err)
	var stored SharedRelayAttempt
	require.NoError(t, db.First(&stored).Error)
	assert.Equal(t, receipt, stored.Receipt)
	assert.Equal(t, RelayReview, stored.State)
	require.NoError(t, db.Model(&stored).Update("state", RelaySettled).Error)
	fresh, err := CaptureRelayReceipt(db, attempt.AttemptID, receipt)
	require.NoError(t, err)
	assert.False(t, fresh)
}
