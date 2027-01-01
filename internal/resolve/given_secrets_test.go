package resolve

import (
	"strings"
	"testing"
)

// A secret from the environment that an entry uses is a setting that refers to it, and one
// that nothing uses is its declaration alone.
func TestGivenSecretsOfEnvironment(t *testing.T) {
	r := givenOf(t, "entries: {web: {uses: [api_key]}, worker: {uses: [api_key, renamed]}, idle: {}}\n"+
		"secrets: {api_key: {}, renamed: {from: env, name: PARTNER_TOKEN}, unused: {}}\ntargets: {cloud: {"+givenCloud+"}}\n")
	givenFindings(t, r)
	givenUsable(t, r, "cloud", true)
	got := givenBuilt(t, r, "cloud")
	key := "API_KEY* secret api_key | secret api_key"
	givenSettings(t, givenUnit(t, got, "web"), key)
	givenSettings(t, givenUnit(t, got, "worker"), key, "PARTNER_TOKEN* secret renamed | secret renamed")
	givenSettings(t, givenUnit(t, got, "idle"))
	secrets := []string{}
	for _, s := range got.Secrets {
		secrets = append(secrets, s.Name+" from "+s.From+" read by "+strings.Join(s.Readers, " "))
		if s.ID != "" {
			t.Errorf("the secret %s has the id %s", s.Name, s.ID)
		}
	}
	same(t, secrets, []string{"api_key from env read by web worker", "renamed from env read by worker", "unused from env read by "})
	for _, u := range got.Units {
		for _, s := range u.Settings {
			if s.value != nil || s.constant {
				t.Errorf("the secret %s of %s has a value", s.Name, u.Name)
			}
		}
	}
}
