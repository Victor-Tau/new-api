package service

import (
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func useTestSessionSecret(t *testing.T) {
	t.Helper()
	previous := common.SessionSecret
	common.SessionSecret = "test-session-secret-with-sufficient-entropy"
	t.Cleanup(func() { common.SessionSecret = previous })
}

func seedProofSession(t *testing.T, identity AuthIdentity) {
	t.Helper()
	require.NoError(t, model.DB.Create(&model.UserSession{
		SID: identity.SessionID, UserID: identity.UserID, UserAuthVersion: identity.UserAuthVersion, Version: identity.SessionVersion,
		Status: model.UserSessionStatusActive, ExpiresAt: time.Now().Add(time.Minute).Unix(), RefreshHash: "test",
	}).Error)
}

func TestAccessTokenRoundTripAndPurposeIsolation(t *testing.T) {
	setupAuthSessionTestDB(t)
	useTestSessionSecret(t)
	identity := AuthIdentity{UserID: 42, SessionID: "session-1", UserAuthVersion: 3, SessionVersion: 2}

	token, expiresAt, err := IssueAccessToken(identity)
	require.NoError(t, err)
	assert.Positive(t, expiresAt)

	parsed, err := ParseAccessToken(token)
	require.NoError(t, err)
	assert.Equal(t, identity, parsed)

	binding, err := BindVerificationOperation(VerificationOperation{Scope: "channel.key.read", Context: []byte(`{"channel_id":123}`)})
	require.NoError(t, err)
	seedProofSession(t, identity)
	proof, _, err := IssueSecurityProof(identity, "2fa", binding)
	require.NoError(t, err)
	_, err = ParseAccessToken(proof)
	assert.ErrorIs(t, err, ErrAuthTokenInvalid)
}

func TestAccessTokenRejectsTampering(t *testing.T) {
	useTestSessionSecret(t)
	identity := AuthIdentity{UserID: 42, SessionID: "session-1", UserAuthVersion: 1, SessionVersion: 1}
	token, _, err := IssueAccessToken(identity)
	require.NoError(t, err)

	tamperAt := len(token) - 2
	replacement := "x"
	if token[tamperAt] == 'x' {
		replacement = "y"
	}
	tampered := token[:tamperAt] + replacement + token[tamperAt+1:]
	_, err = ParseAccessToken(tampered)
	assert.ErrorIs(t, err, ErrAuthTokenInvalid)

	_, internal, err := ParseDashboardAccessToken(tampered)
	assert.True(t, internal)
	assert.ErrorIs(t, err, ErrAuthTokenInvalid)
}

func TestDashboardAccessTokenClassification(t *testing.T) {
	setupAuthSessionTestDB(t)
	useTestSessionSecret(t)

	identity, internal, err := ParseDashboardAccessToken("opaque.key.with-dots")
	require.NoError(t, err)
	assert.False(t, internal)
	assert.Empty(t, identity)

	external := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": "external-issuer",
		"aud": authTokenAudience,
		"exp": time.Now().Add(time.Minute).Unix(),
	})
	externalRaw, err := external.SignedString([]byte("external-secret"))
	require.NoError(t, err)
	_, internal, err = ParseDashboardAccessToken(externalRaw)
	require.NoError(t, err)
	assert.False(t, internal)

	unknownUse := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss":       authTokenIssuer,
		"aud":       authTokenAudience,
		"token_use": "third_party",
		"exp":       time.Now().Add(time.Minute).Unix(),
	})
	unknownUseRaw, err := unknownUse.SignedString([]byte("external-secret"))
	require.NoError(t, err)
	_, internal, err = ParseDashboardAccessToken(unknownUseRaw)
	require.NoError(t, err)
	assert.False(t, internal)

	binding, err := BindVerificationOperation(VerificationOperation{Scope: "channel.key.read", Context: []byte(`{"channel_id":123}`)})
	require.NoError(t, err)
	identity = AuthIdentity{UserID: 42, SessionID: "session-1", UserAuthVersion: 1, SessionVersion: 1}
	seedProofSession(t, identity)
	proof, _, err := IssueSecurityProof(identity, "2fa", binding)
	require.NoError(t, err)
	_, internal, err = ParseDashboardAccessToken(proof)
	assert.True(t, internal)
	assert.ErrorIs(t, err, ErrAuthTokenInvalid)

	expiredClaims := authClaims{
		TokenUse:        accessTokenUse,
		SessionID:       "expired-session",
		UserAuthVersion: 1,
		SessionVersion:  1,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    authTokenIssuer,
			Subject:   "42",
			Audience:  jwt.ClaimStrings{authTokenAudience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Minute)),
			NotBefore: jwt.NewNumericDate(time.Now().Add(-2 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-2 * time.Minute)),
			ID:        "expired-token",
		},
	}
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, expiredClaims).SignedString(authSigningKey(accessTokenUse))
	require.NoError(t, err)
	_, internal, err = ParseDashboardAccessToken(expired)
	assert.True(t, internal)
	assert.ErrorIs(t, err, ErrAuthTokenExpired)
}

func TestSecurityProofBindsIdentityAndOperation(t *testing.T) {
	setupAuthSessionTestDB(t)
	useTestSessionSecret(t)
	identity := AuthIdentity{UserID: 42, SessionID: "session-1", UserAuthVersion: 3, SessionVersion: 2}
	seedProofSession(t, identity)
	operation := VerificationOperation{Scope: "channel.key.read", Context: []byte(`{"channel_id":123}`)}
	binding, err := BindVerificationOperation(operation)
	require.NoError(t, err)
	proof, _, err := IssueSecurityProof(identity, "2fa", binding)
	require.NoError(t, err)

	claims, err := verifySecurityProof(proof, identity, binding)
	require.NoError(t, err)
	assert.Equal(t, "2fa", claims.Method)

	wrongScope, err := BindVerificationOperation(VerificationOperation{Scope: "passkey.delete"})
	require.NoError(t, err)
	_, err = verifySecurityProof(proof, identity, wrongScope)
	assert.ErrorIs(t, err, ErrProofScope)

	otherChannel, err := BindVerificationOperation(VerificationOperation{Scope: "channel.key.read", Context: []byte(`{"channel_id":456}`)})
	require.NoError(t, err)
	_, err = verifySecurityProof(proof, identity, otherChannel)
	assert.ErrorIs(t, err, ErrProofContext)

	otherSession := identity
	otherSession.SessionID = "session-2"
	_, err = verifySecurityProof(proof, otherSession, binding)
	assert.True(t, errors.Is(err, ErrAuthTokenInvalid))

	claims, err = parseAuthClaims(proof, securityProofTokenUse, authSigningKey(securityProofTokenUse))
	require.NoError(t, err)
	claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(authSigningKey(securityProofTokenUse))
	require.NoError(t, err)
	_, err = ConsumeOperationProof(expired, identity, operation)
	assert.ErrorIs(t, err, ErrAuthTokenExpired)
}

func TestSecurityProofBindsAccessTokenSession(t *testing.T) {
	setupAuthSessionTestDB(t)
	useTestSessionSecret(t)
	identity := AuthIdentity{UserID: 42, SessionID: model.AccessTokenSessionID(7), UserAuthVersion: 3, SessionVersion: model.AccessTokenSessionVersion}
	binding, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeTwoFADisable})
	require.NoError(t, err)
	proof, _, err := IssueSecurityProof(identity, "password", binding)
	require.NoError(t, err)

	claims, err := verifySecurityProof(proof, identity, binding)
	require.NoError(t, err)
	assert.Equal(t, identity.SessionID, claims.SessionID)

	for _, sessionID := range []string{model.AccessTokenSessionID(8), "session-1"} {
		other := identity
		other.SessionID = sessionID
		_, err = verifySecurityProof(proof, other, binding)
		assert.ErrorIs(t, err, ErrAuthTokenInvalid, sessionID)
	}
}

func TestOrganizationProofBindsSiteActionTargetAndBody(t *testing.T) {
	useTestSessionSecret(t)
	user := setupAuthSessionTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Site{}, &model.PasskeyCredential{}, &model.TwoFA{}))
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleAdminUser).Error)
	kind := model.SitePlatform
	site := model.Site{Kind: kind, SystemKey: &kind, PathKey: []byte(kind), Status: "active"}
	require.NoError(t, model.DB.Create(&site).Error)
	session := model.UserSession{
		UserID: user.Id, UserAuthVersion: user.AuthVersion, SID: "organization-proof-session",
		Status: model.UserSessionStatusActive, Version: 1, ExpiresAt: time.Now().Unix() + 60, RefreshHash: "test",
	}
	session.SiteID = site.ID
	require.NoError(t, model.DB.Create(&session).Error)
	identity := AuthIdentity{UserID: user.Id, SessionID: session.SID, UserAuthVersion: user.AuthVersion, SessionVersion: session.Version}
	_, err := GetVerificationRequirements(identity, VerificationScopeOrganization)
	require.ErrorIs(t, err, ErrVerificationUnavailable)
	require.NoError(t, model.DB.Create(&model.TwoFA{UserId: user.Id, IsEnabled: true, Secret: "JBSWY3DPEHPK3PXP"}).Error)
	pat := identity
	pat.SessionID = model.AccessTokenSessionID(7)
	_, err = GetVerificationRequirements(pat, VerificationScopeOrganization)
	assert.ErrorIs(t, err, ErrVerificationForbidden)

	operation := func(siteID, orgID, targetID int, action, body string) VerificationOperation {
		op, err := OrganizationOperation(siteID, orgID, targetID, action, []byte(body))
		require.NoError(t, err)
		return op
	}
	const payload = `{"amount":100,"reason":"test note"}`
	op := operation(site.ID, 5, 9, "reverse", payload)
	assert.NotContains(t, string(op.Context), "test note")
	binding, err := BindVerificationOperation(op)
	require.NoError(t, err)
	_, err = CompleteSecurityVerification(identity, binding, VerificationMethodPassword)
	assert.ErrorIs(t, err, ErrProofMethod)
	proof, err := CompleteSecurityVerification(identity, binding, VerificationMethodTwoFA)
	require.NoError(t, err)
	for _, other := range []VerificationOperation{
		operation(site.ID+1, 5, 9, "reverse", payload),
		operation(site.ID, 6, 9, "reverse", payload),
		operation(site.ID, 5, 10, "reverse", payload),
		operation(site.ID, 5, 9, "credit", payload),
		operation(site.ID, 5, 9, "reverse", `{"amount":101,"reason":"test note"}`),
	} {
		_, err = ConsumeOperationProof(proof.ProofToken, identity, other)
		assert.ErrorIs(t, err, ErrProofContext)
	}
	_, err = ConsumeOperationProof(proof.ProofToken, identity, op)
	require.NoError(t, err)
	_, err = ConsumeOperationProof(proof.ProofToken, identity, op)
	assert.ErrorIs(t, err, ErrProofConsumed)

	memberAction := operation(site.ID, 5, 9, "update_member", payload)
	binding, err = BindVerificationOperation(memberAction)
	require.NoError(t, err)
	proof, err = CompleteSecurityVerification(identity, binding, VerificationMethodTwoFA)
	require.NoError(t, err)
	_, err = ConsumeOperationProof(proof.ProofToken, identity, memberAction)
	assert.ErrorIs(t, err, ErrVerificationForbidden)

	const replacement = `{"action":"replace","service":"relay","channel_id":9,"credential":{"keys":["relay-fixture-key"]}}`
	config := operation(site.ID, 0, 9, "service_config", replacement)
	assert.NotContains(t, string(config.Context), "relay-fixture-key")
	binding, err = BindVerificationOperation(config)
	require.NoError(t, err)
	proof, err = CompleteSecurityVerification(identity, binding, VerificationMethodTwoFA)
	require.NoError(t, err)
	_, err = ConsumeOperationProof(proof.ProofToken, identity, config)
	assert.ErrorIs(t, err, ErrVerificationForbidden)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	proof, err = CompleteSecurityVerification(identity, binding, VerificationMethodTwoFA)
	require.NoError(t, err)
	for _, altered := range []VerificationOperation{
		operation(site.ID, 0, 10, "service_config", replacement),
		operation(site.ID, 0, 9, "service_config", replacement+" "),
	} {
		_, err = ConsumeOperationProof(proof.ProofToken, identity, altered)
		assert.ErrorIs(t, err, ErrProofContext)
	}
	_, err = ConsumeOperationProof(proof.ProofToken, identity, config)
	require.NoError(t, err)
	_, err = ConsumeOperationProof(proof.ProofToken, identity, config)
	assert.ErrorIs(t, err, ErrProofConsumed)
	proof, err = CompleteSecurityVerification(identity, binding, VerificationMethodTwoFA)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	_, err = ConsumeOperationProof(proof.ProofToken, identity, config)
	assert.ErrorIs(t, err, ErrAuthTokenExpired)
}

func TestOrganizationProofRejectsInvalidContext(t *testing.T) {
	for _, ctx := range []string{`{}`, `{"action":"create"}`,
		`{"site_id":1,"organization_id":null,"target_id":0,"action":"create","payload_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`,
		`{"site_id":1,"organization_id":5,"target_id":0,"action":"credit","payload_sha256":"invalid"}`,
	} {
		_, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeOrganization, Context: []byte(ctx)})
		assert.ErrorIs(t, err, ErrVerificationContextInvalid)
	}
	_, err := OrganizationOperation(1, 2, 0, "disable_member", nil)
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)
	_, err = OrganizationOperation(1, 2, 0, "admin_grants", nil)
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)
	_, err = OrganizationOperation(1, 0, 3, "admin_grants", nil)
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)
	_, err = OrganizationOperation(1, 2, 3, "unknown", nil)
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)
}
