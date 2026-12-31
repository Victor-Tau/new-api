package serviceconfig

import (
	"math"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/internal/domain"
)

type Field struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Secret     bool   `json:"secret,omitempty"`
	Min        int    `json:"min,omitempty"`
	Max        int    `json:"max,omitempty"`
	Value      string `json:"value,omitempty"`
	Configured bool   `json:"configured"`
	Managed    bool   `json:"managed"`
	Pending    bool   `json:"pending"`
	Next       string `json:"next,omitempty"`
	Reset      bool   `json:"reset,omitempty"`
}

// Only registered settings can become environment entries. Paths, credentials
// establishing the service identity and database ownership are never copied
// into a response or accepted as generic environment overrides.
func catalog(owner string) map[string]Field {
	fields := map[string]Field{}
	add := func(kind, names string, min, max int) {
		for _, name := range strings.Fields(names) {
			fields[name] = Field{Name: name, Kind: kind, Min: min, Max: max, Secret: kind == "profiles" || kind == "secret" || kind == "sealed-url" || kind == "fixed"}
		}
	}
	add("fixed", "NEW_API_SERVICE INTERNAL_CA_FILE INTERNAL_CERT_FILE INTERNAL_KEY_FILE", 0, 0)
	add("language", "DEFAULT_LANGUAGE", 0, 0)
	add("log", "--log-dir", 0, 0)
	add("number", "MAX_REQUEST_BODY_MB MAX_FILE_DOWNLOAD_MB STREAM_SCANNER_MAX_BUFFER_MB", 1, 4096)
	add("number", "RELAY_TIMEOUT RELAY_RESPONSE_HEADER_TIMEOUT RELAY_IDLE_CONN_TIMEOUT RELAY_HTTP2_PING_IDLE_TIMEOUT RELAY_HTTP2_PING_TIMEOUT", 0, 86400)
	add("number", "STREAMING_TIMEOUT", 1, 86400)
	add("number", "RELAY_MAX_IDLE_CONNS RELAY_MAX_IDLE_CONNS_PER_HOST", 0, 100000)
	add("number", "IMAGE_REENCODE_CONCURRENCY", 0, 1024)
	add("boolean", "FORCE_STREAM_OPTION CountToken GET_MEDIA_TOKEN GET_MEDIA_TOKEN_NOT_STREAM DIFY_DEBUG", 0, 0)
	add("text", "AZURE_DEFAULT_API_VERSION COHERE_SAFETY_SETTING ALI_ANTHROPIC_MESSAGES_MODELS", 0, 0)
	if owner != domain.Platform {
		add("fixed", "INTERNAL_LISTEN", 0, 0)
	}
	if owner == domain.Platform || owner == domain.Relay {
		add("fixed", "CPR_TRANSFER_PROFILES_FILE", 0, 0)
		add("profiles", "CPR_TRANSFER_PROFILES", 0, 0)
	}
	if owner == domain.Relay {
		add("fixed", "RELAY_STATE_DIR RELAY_DISABLED_CHANNELS_FILE", 0, 0)
		return fields
	}
	add("fixed", "SQL_DSN LOG_SQL_DSN SITE_SETTINGS_FILE INTERNAL_RELAY_URL SESSION_SECRET CRYPTO_SECRET SESSION_COOKIE_SECURE SESSION_COOKIE_TRUSTED_URL RETAIL_SITE_PATH HOST PORT", 0, 0)
	add("number", "SHUTDOWN_TIMEOUT_SECONDS", 1, 180)
	add("number", "USER_SESSION_ACTIVE_LIMIT USER_SESSION_ISSUANCE_LIMIT USER_SESSION_ISSUANCE_WINDOW_SECONDS USER_SESSION_REVOKED_RETENTION_DAYS USER_SESSION_HOURLY_ALERT_THRESHOLD", 1, 31536000)
	add("hash", "ACCOUNT_PASSWORD_HASH_ALGORITHM", 0, 0)
	add("proxies", "TRUSTED_PROXIES", 0, 0)
	add("domains", "TRUSTED_REDIRECT_DOMAINS", 0, 0)
	add("boolean", "PASSWORD_LOGIN_ENCRYPTION_ENABLED ERROR_LOG_ENABLED DEBUG SMTP_STARTTLS_ENABLE", 0, 0)
	add("number", "SQL_MAX_IDLE_CONNS SQL_MAX_OPEN_CONNS SQL_MAX_LIFETIME LOG_SQL_MAX_IDLE_CONNS LOG_SQL_MAX_OPEN_CONNS LOG_SQL_MAX_LIFETIME SQL_SLOW_THRESHOLD_MS", 0, 1000000)
	add("number", "CONSUME_LOG_LANES", 1, 4)
	add("number", "CONSUME_LOG_WAIT_US", 0, 1000)
	add("number", "NOTIFY_LIMIT_COUNT NOTIFICATION_LIMIT_DURATION_MINUTE ANONYMOUS_REQUEST_BODY_LIMIT_KB", 1, 1048576)
	for _, prefix := range []string{"GLOBAL_API", "GLOBAL_WEB", "GLOBAL_STATIC", "CRITICAL", "SEARCH"} {
		add("boolean", prefix+"_RATE_LIMIT_ENABLE", 0, 0)
		add("number", prefix+"_RATE_LIMIT "+prefix+"_RATE_LIMIT_DURATION", 1, 10000000)
	}
	add("boolean", "site.SMTPSSLEnabled site.SMTPStartTLSEnabled site.TurnstileCheckEnabled", 0, 0)
	add("number", "site.SMTPPort", 1, 65535)
	add("email", "site.EmailProvider", 0, 0)
	add("text", "site.SMTPServer site.SMTPFrom site.ResendFrom site.SMTPAccount site.TurnstileSiteKey", 0, 0)
	add("secret", "site.SMTPToken site.ResendApiKey site.TurnstileSecretKey", 0, 0)
	if owner == domain.Platform {
		add("fixed", "INTERNAL_RETAIL_URL INTERNAL_ENTERPRISE_URL", 0, 0)
		add("number", "CHANNEL_UPDATE_FREQUENCY CHANNEL_TEST_FREQUENCY CHANNEL_UPSTREAM_MODEL_UPDATE_TASK_INTERVAL_MINUTES SYNC_HTTP_TIMEOUT_SECONDS SYNC_HTTP_MAX_MB", 1, 1440)
		add("number", "POLLING_INTERVAL CHANNEL_UPSTREAM_MODEL_UPDATE_MIN_CHECK_INTERVAL_SECONDS", 0, 86400)
		add("number", "SYNC_HTTP_RETRY", 0, 20)
		add("boolean", "CHANNEL_TEST_ENABLED CHANNEL_UPSTREAM_MODEL_UPDATE_TASK_ENABLED", 0, 0)
		add("url", "SYNC_UPSTREAM_BASE UMAMI_SCRIPT_URL", 0, 0)
		add("identifier", "UMAMI_WEBSITE_ID GOOGLE_ANALYTICS_ID", 0, 0)
	} else {
		add("number", "RELAY_MAX_IN_FLIGHT RELAY_MAX_STREAMS RELAY_MAX_WAITING RELAY_QUEUE_TIMEOUT_MS RELAY_MAX_IN_FLIGHT_PER_USER RELAY_MAX_IN_FLIGHT_PER_CHANNEL", 0, 1000000)
	}
	if owner == domain.Enterprise {
		add("fixed", "ORG_SQL_DSN", 0, 0)
		add("sealed-url", "ORGANIZATION_CLICKHOUSE_URL", 0, 0)
	}
	if owner == domain.Retail {
		add("number", "SUBSCRIPTION_PLAN_CACHE_TTL SUBSCRIPTION_PLAN_CACHE_CAP SUBSCRIPTION_PLAN_INFO_CACHE_TTL SUBSCRIPTION_PLAN_INFO_CACHE_CAP", 1, 10000000)
		add("boolean", "UPDATE_TASK GENERATE_DEFAULT_TOKEN site.EmailVerificationEnabled site.EmailDomainRestrictionEnabled site.EmailAliasRestrictionEnabled site.GitHubOAuthEnabled site.StripePromotionCodesEnabled", 0, 0)
		add("url", "LINUX_DO_TOKEN_ENDPOINT LINUX_DO_USER_ENDPOINT site.PayAddress", 0, 0)
		add("secret", "site.EpayKey site.GitHubClientSecret site.StripeApiSecret site.StripeWebhookSecret site.CreemApiKey site.CreemWebhookSecret", 0, 0)
		add("text", "site.EmailDomainWhitelist site.EpayId site.GitHubClientId site.StripePriceId", 0, 0)
		add("decimal", "site.Price site.StripeUnitPrice", 0, 0)
		add("number", "site.MinTopUp site.StripeMinTopUp", 1, 10000000)
		add("json", "site.PayMethods site.TopupGroupRatio site.GroupRatio site.GroupGroupRatio site.CreemProducts", 0, 0)
	}
	return fields
}

var simpleName = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")

func (f Field) valid(v string) bool {
	if len(v) > 512<<10 || strings.ContainsRune(v, 0) {
		return false
	}
	switch f.Kind {
	case "boolean":
		return v == "true" || v == "false"
	case "profiles":
		return cprtransfer.ValidManifest(v)
	case "language":
		return v == "zh-CN" || v == "en"
	case "hash":
		return v == "argon2id" || v == "bcrypt"
	case "email":
		return v == "smtp" || v == "resend"
	case "identifier":
		return simpleName.MatchString(v)
	case "log":
		return simpleName.MatchString(strings.TrimPrefix(v, "./"))
	case "number":
		n, err := strconv.Atoi(v)
		return err == nil && n >= f.Min && n <= f.Max
	case "decimal":
		n, err := strconv.ParseFloat(v, 64)
		return err == nil && n > 0 && !math.IsInf(n, 0) && n <= 1e9
	case "json":
		switch f.Name {
		case "site.GroupRatio":
			var ratios map[string]*float64
			return common.UnmarshalJsonStr(v, &ratios) == nil && validRatios(ratios)
		case "site.GroupGroupRatio":
			var groups map[string]map[string]*float64
			if common.UnmarshalJsonStr(v, &groups) != nil || groups == nil {
				return false
			}
			for name, ratios := range groups {
				if strings.TrimSpace(name) == "" || !validRatios(ratios) {
					return false
				}
			}
			return true
		}
		var val any
		if common.UnmarshalJsonStr(v, &val) != nil {
			return false
		}
		switch val.(type) {
		case []any, map[string]any:
			return true
		}
	case "url", "sealed-url":
		u, err := url.Parse(v)
		return err == nil && u.Scheme == "https" && u.Hostname() != "" && (u.User == nil || f.Secret) && u.RawQuery == "" && u.Fragment == "" && !strings.ContainsAny(v, "\"'<> \t\r\n")
	case "domains":
		for _, item := range strings.Split(v, ",") {
			u, err := url.Parse("https://" + item)
			if err != nil || u.Hostname() == "" || u.Hostname() != item {
				return false
			}
		}
		return true
	case "proxies":
		items, defaults, err := common.ResolveTrustedProxies(v)
		if err != nil || defaults {
			return false
		}
		for _, item := range items {
			if _, err := netip.ParseAddr(item); err != nil {
				if _, err = netip.ParsePrefix(item); err != nil {
					return false
				}
			}
		}
		return true
	case "secret":
		return strings.TrimSpace(v) != ""
	case "text":
		return len(v) <= 4096 && strings.TrimSpace(v) != "" && !strings.ContainsAny(v, "\r\n")
	}
	return false
}

func validRatios(ratios map[string]*float64) bool {
	if ratios == nil {
		return false
	}
	for name, ratio := range ratios {
		if strings.TrimSpace(name) == "" || ratio == nil || math.IsNaN(*ratio) || math.IsInf(*ratio, 0) || *ratio < 0 {
			return false
		}
	}
	return true
}
