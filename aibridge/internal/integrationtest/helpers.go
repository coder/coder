package integrationtest

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/aibridge/config"
	"github.com/coder/coder/v2/aibridge/internal/testutil"
	"github.com/coder/coder/v2/aibridge/recorder"
)

// anthropicCfg creates a minimal Anthropic config for testing.
func anthropicCfg(url string, client *http.Client, key string) config.Anthropic {
	return config.Anthropic{
		BaseURL:    url,
		HTTPClient: client,
		KeyPool:    testutil.SingleKeyPool(config.ProviderAnthropic, key),
	}
}

func anthropicCfgWithAPIDump(upstream *httptest.Server, key, dumpDir string) config.Anthropic {
	cfg := anthropicCfg(upstream.URL, upstream.Client(), key)
	cfg.APIDumpDir = dumpDir
	return cfg
}

// bedrockCfg returns a test AWS Bedrock config pointing at the given URL.
func bedrockCfg(url string) *config.AWSBedrock {
	return &config.AWSBedrock{
		Region:          "us-west-2",
		AccessKey:       "test-access-key",
		AccessKeySecret: "test-secret-key",
		Model:           "beddel",  // This model should override the request's given one.
		SmallFastModel:  "modrock", // Unused but needed for validation.
		BaseURL:         url,
	}
}

// openAICfg creates a minimal OpenAI config for testing.
func openAICfg(url string, client *http.Client, key string) config.OpenAI {
	return config.OpenAI{
		BaseURL:    url,
		HTTPClient: client,
		KeyPool:    testutil.SingleKeyPool(config.ProviderOpenAI, key),
	}
}

func openaiCfgWithAPIDump(upstream *httptest.Server, key, dumpDir string) config.OpenAI {
	cfg := openAICfg(upstream.URL, upstream.Client(), key)
	cfg.APIDumpDir = dumpDir
	return cfg
}

// newLogger creates a test logger at Debug level.
func newLogger(t *testing.T) slog.Logger {
	t.Helper()
	return slogtest.Make(t, &slogtest.Options{}).Leveled(slog.LevelDebug)
}

func newModelThought(content, source string) recorder.ModelThoughtRecord {
	return recorder.ModelThoughtRecord{
		Content: content,
		Metadata: recorder.Metadata{
			"source": source,
		},
	}
}
