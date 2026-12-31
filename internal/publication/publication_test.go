package publication

import (
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVersionedProjectionAndRollback(t *testing.T) {
	if domain.Current() == "" {
		domain.Set(domain.Platform)
	}
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&PolicyRelease{}, &PolicyDelivery{}, &model.Channel{}, &model.Ability{}, &model.Option{}, &model.Model{}, &model.Vendor{}, &model.ModelGroup{}, &model.ModelGroupChannel{}, &model.ModelGroupModel{}))
	c := model.Channel{Id: 1, Name: "example", Key: "upstream-secret", Type: constant.ChannelTypeOpenAI, Models: "chat", Group: "VIP0", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&c).Error)
	group := model.ModelGroup{Code: "legacy", Name: "Legacy", Enabled: true, BaseRatio: 1}
	require.NoError(t, db.Create(&group).Error)
	require.NoError(t, db.Create(&model.ModelGroupChannel{ModelGroupID: group.ID, ChannelID: c.Id}).Error)
	require.NoError(t, db.Create(&model.ModelGroupModel{ModelGroupID: group.ID, Model: "chat"}).Error)
	meta := model.Model{ModelName: "chat", Status: 1}
	require.NoError(t, db.Create(&meta).Error)
	require.NoError(t, db.Model(&meta).UpdateColumn("status", 0).Error)
	draft, err := Inspect(db, 0)
	require.NoError(t, err)
	for _, site := range draft.Draft[1:] {
		require.Len(t, site.Groups, 1)
		assert.Empty(t, site.Groups[0].Models)
	}
	require.NoError(t, db.Model(&meta).UpdateColumn("status", 1).Error)
	require.NoError(t, db.Create(&[]model.Option{{Key: "RegisterEnabled", Value: "true"}, {Key: "SMTPToken", Value: "mail-secret"}}).Error)
	p, err := Inspect(db, 0)
	require.NoError(t, err)
	require.Len(t, p.Draft, 3)
	for _, site := range p.Draft[1:] {
		require.Len(t, site.Groups, 1)
		assert.Equal(t, []string{"chat"}, site.Groups[0].Models)
	}
	assert.Empty(t, p.Draft[0].Options)
	assert.Equal(t, "CHANNEL_1", p.Draft[0].Channels[0].CredentialRef)
	assert.Empty(t, p.Draft[1].Channels[0].BaseURL)
	assert.Empty(t, p.Draft[1].Channels[0].CredentialRef)
	assert.Empty(t, p.Draft[2].Options)
	require.NoError(t, db.First(&c, c.Id).Error)
	assert.Equal(t, model.ChannelVariantDigest(c), p.Draft[2].Channels[0].Variant)
	require.Len(t, p.Draft[1].Options, 1)
	b, err := common.Marshal(p)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "secret")
	first, err := Publish(db, 1, "p1", p.Approval)
	require.NoError(t, err)
	assert.Equal(t, int64(1), first.Version)
	_, err = Publish(db, 1, "duplicate", p.Approval)
	require.ErrorIs(t, err, ErrConflict)
	p, err = Inspect(db, 0)
	require.NoError(t, err)
	require.Len(t, p.Delivery, 3)
	require.NoError(t, db.Model(&c).Update("status", common.ChannelStatusManuallyDisabled).Error)
	_, err = Publish(db, 1, "stale", p.Approval)
	require.ErrorIs(t, err, ErrConflict)
	p, err = Inspect(db, 0)
	require.NoError(t, err)
	assert.Empty(t, p.Draft[0].Channels)
	_, err = Publish(db, 1, "p2", p.Approval)
	require.NoError(t, err)
	p, err = Inspect(db, 1)
	require.NoError(t, err)
	require.Len(t, p.Draft[0].Channels, 1)
	v, err := Publish(db, 1, "rollback", p.Approval)
	require.NoError(t, err)
	assert.Equal(t, int64(3), v.Version)
	assert.Equal(t, first.Checksum, v.Checksum)
}

func TestSubscriberRejectsExpiredStaleAndConflictingData(t *testing.T) {
	db := testdb.Open(t)
	old := model.DB
	model.DB = db
	model.InitOptionMap()
	t.Cleanup(func() { model.DB = old; active.Store(nil); currentDigest = "" })
	require.NoError(t, db.AutoMigrate(&InstalledPolicy{}, &model.Channel{}, &model.Ability{}, &model.Option{}))
	s := Snapshot{Target: domain.Retail, Version: 2, ExpiresAt: time.Now().Add(time.Hour).Unix(), Channels: []Channel{{ID: 3, Type: constant.ChannelTypeOpenAI, Models: "chat", Group: "VIP0"}}}
	send := func(s Snapshot) (Receipt, error) {
		raw, err := common.Marshal(s)
		require.NoError(t, err)
		return installVersion(domain.Retail, envelope{checksum(raw), raw}, false)
	}
	ack, err := send(s)
	require.NoError(t, err)
	replay, err := send(s)
	require.NoError(t, err)
	assert.Equal(t, ack, replay)
	s.Channels[0].Models = "replacement"
	_, err = send(s)
	require.Error(t, err)
	s.Version = 1
	_, err = send(s)
	require.Error(t, err)
	s.Version = 3
	s.ExpiresAt = time.Now().Unix() - 1
	_, err = send(s)
	require.Error(t, err)
	s.ExpiresAt = time.Now().Add(time.Hour).Unix()
	s.Options = []model.Option{{Key: "SMTPToken", Value: "rejected"}}
	_, err = send(s)
	require.Error(t, err)
	var c model.Channel
	require.NoError(t, db.Take(&c).Error)
	assert.Empty(t, c.Key)
	assert.Equal(t, "chat", c.Models)
	current, err := Current()
	require.NoError(t, err)
	assert.Equal(t, int64(2), current.Version)
	s.Options = []model.Option{{Key: "RegisterEnabled", Value: "false"}}
	_, err = send(s)
	require.NoError(t, err)
	assert.False(t, common.RegisterEnabled)
	s.Version++
	s.Options = nil
	_, err = send(s)
	require.NoError(t, err)
	assert.True(t, common.RegisterEnabled)
}

func TestRetiredPublicationCannotBeReplayed(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&PolicyRelease{}, &PolicyDelivery{}))
	require.NoError(t, db.Create(&PolicyRelease{Version: 2}).Error)
	for _, target := range subscribers {
		raw, err := common.Marshal(map[string]any{"plugins": map[string]string{"source": "old-script-marker"}, "target": target, "version": 1, "expires_at": time.Now().Add(time.Hour).Unix()})
		require.NoError(t, err)
		e := envelope{checksum(raw), raw}
		body, err := common.Marshal(e)
		require.NoError(t, err)
		delivery := PolicyDelivery{Version: 1, Target: target, Checksum: e.Checksum, Body: body}
		require.NoError(t, db.Create(&delivery).Error)
		assert.Equal(t, http.StatusConflict, deliver(t.Context(), delivery))
		_, err = installVersion(target, e, false)
		require.ErrorIs(t, err, errInvalid)
	}
	preview, err := Inspect(db, 1)
	require.ErrorIs(t, err, errInvalid)
	assert.Empty(t, preview.Draft)
}
