package agent

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
)

const zcodeGlobalPlan = "account:zai-individual-coding-plan"
const zcodeChinaPlan = "account:bigmodel-individual-coding-plan"

func (s quotaSource) zcode(ctx context.Context) (Quota, error) {
	dir := s.dir("ZCODE_HOME", ".zcode")
	if base := strings.TrimSpace(s.getenv("ZCODE_DATA_BASE_DIR")); base != "" {
		dir = filepath.Join(s.dir("ZCODE_DATA_BASE_DIR"), ".zcode")
	}
	if dir != "" {
		if host, key, configured := s.zcodeV2Login(dir); configured {
			return s.zcodeWeb(ctx, host, key)
		}
		var config struct {
			Model     json.RawMessage `json:"model"`
			Providers map[string]struct {
				Options struct {
					Key string `json:"apiKey"`
					URL string `json:"baseURL"`
				} `json:"options"`
			} `json:"provider"`
		}
		if saved, ok := quotaJSON[json.RawMessage](filepath.Join(dir, "cli", "config.json")); ok && json.Unmarshal(saved, &config) == nil {
			var model string
			if json.Unmarshal(config.Model, &model) != nil {
				var selection struct {
					Main string `json:"main"`
				}
				_ = json.Unmarshal(config.Model, &selection)
				model = selection.Main
			}
			if provider, _, ok := strings.Cut(model, "/"); ok {
				options := config.Providers[provider].Options
				if options.Key != "" {
					return s.zcodeWeb(ctx, zcodeQuotaHost(options.URL), options.Key)
				}
			}
		}
	}
	if key := s.getenv("ZAI_CODING_PLAN_API_KEY"); key != "" {
		return s.zcodeWeb(ctx, "api.z.ai", key)
	}
	key := firstNonEmpty(s.getenv("ZHIPU_API_KEY"), s.getenv("BIGMODEL_API_KEY"), s.getenv("GLM_API_KEY"))
	return s.zcodeWeb(ctx, "open.bigmodel.cn", key)
}

func (s quotaSource) zcodeV2Login(dir string) (host, key string, configured bool) {
	path := filepath.Join(dir, "v2", "provider_config.json")
	if s.getenv("ZCODE_PERSONAL_PROVIDER_CONFIG_FILE") != "" {
		path = s.dir("ZCODE_PERSONAL_PROVIDER_CONFIG_FILE")
	}
	var config struct {
		Schema int `json:"schemaVersion"`
		Config struct {
			Model struct {
				Provider string `json:"providerId"`
			} `json:"defaultModelSelection"`
		} `json:"config"`
	}
	saved, ok := quotaJSON[json.RawMessage](path)
	if !ok || json.Unmarshal(saved, &config) != nil || config.Schema != 1 || config.Config.Model.Provider == "" {
		return "", "", false
	}
	id := config.Config.Model.Provider
	switch id {
	case zcodeGlobalPlan:
		host = "api.z.ai"
	case zcodeChinaPlan:
		host = "open.bigmodel.cn"
	default:
		// A legacy login may belong to a different provider than the selected account.
		return "", "", true
	}
	credentials, _ := quotaJSON[map[string]string](filepath.Join(dir, "v2", "credentials.json"))
	secret := strings.TrimSpace(s.getenv("ZCODE_CREDENTIAL_SECRET"))
	if secret == "" {
		name := "unknown"
		if current, err := user.Current(); err == nil {
			name = current.Username
		}
		platform := runtime.GOOS
		if platform == "windows" {
			platform = "win32"
			if i := strings.LastIndexByte(name, '\\'); i >= 0 {
				name = name[i+1:]
			}
		}
		secret = "zcode-credential-fallback:" + platform + ":" + s.home + ":" + name
	}
	identity := strings.TrimSpace(openZCodeCredential(credentials["account-provider:"+id+":identity"], secret))
	if identity == "" {
		return host, "", true
	}
	escaped := strings.NewReplacer("+", "%20", "%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*").Replace(url.QueryEscape(identity))
	value := credentials["account-provider:coding-plan:"+id+":account:"+escaped+":api-key"]
	return host, strings.TrimSpace(openZCodeCredential(value, secret)), true
}

func openZCodeCredential(value, secret string) string {
	encoded, encrypted := strings.CutPrefix(value, "enc:v1:")
	if !encrypted {
		return value
	}
	fields := strings.Split(encoded, ".")
	if len(fields) != 3 {
		return ""
	}
	nonce, nonceErr := base64.RawURLEncoding.DecodeString(fields[0])
	tag, tagErr := base64.RawURLEncoding.DecodeString(fields[1])
	data, dataErr := base64.RawURLEncoding.DecodeString(fields[2])
	if nonceErr != nil || tagErr != nil || dataErr != nil || len(nonce) != 12 || len(tag) != 16 {
		return ""
	}
	key := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ""
	}
	// ZCode stores the authentication tag before the ciphertext. Go's GCM
	// expects it appended, and rejects a credential that fails authentication.
	plain, err := gcm.Open(nil, nonce, append(data, tag...), nil)
	if err != nil {
		return ""
	}
	return string(plain)
}
