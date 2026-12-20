// Package i18n bundles the settings strings in the independent sidecar.
package i18n

import (
	"embed"
	"encoding/json"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

//go:embed locales/*.json
var files embed.FS

var Locales = []string{"en", "zh-Hans", "zh-Hant", "ja", "ko", "es", "fr", "de"}

var Labels = func() map[string]sdui.LocalizedText {
	labels := map[string]sdui.LocalizedText{}
	for _, locale := range Locales {
		b, err := files.ReadFile("locales/" + locale + ".json")
		if err != nil {
			panic(err)
		}
		var words map[string]string
		if err = json.Unmarshal(b, &words); err != nil {
			panic(err)
		}
		for key, v := range words {
			if labels[key] == nil {
				labels[key] = sdui.LocalizedText{}
			}
			labels[key][locale] = v
		}
	}
	return labels
}()
