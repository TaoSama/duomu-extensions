package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestNDJSONHandshakeReportsManifestVersion(t *testing.T) {
	manifestJSON, err := os.ReadFile("duomu-extension.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(manifestJSON, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Version == "" {
		t.Fatal("manifest has no version")
	}

	var out bytes.Buffer
	p := newPeer(&out)
	a := newApp(t.Context(), p, t.Log)
	in := bytes.NewBufferString(`{"id":"h1","method":"initialize","params":{"protocol":1,"extension":{"id":"homeassistant","version":"host-fixture"},"config":{"base_url":"file:///example"}}}` + "\n")
	if err := p.serve(t.Context(), in, a); err != nil {
		t.Fatal(err)
	}
	want := `{"id":"h1","result":{"protocol":1,"id":"homeassistant","version":"` + manifest.Version + `"}}` + "\n"
	if out.String() != want {
		t.Fatalf("initialize reply = %q, want %q", out.String(), want)
	}
}

// The web page's address is for Duomu alone: it is kept from this program, so
// the token cannot go there, and one that arrives anyway is not used.
func TestWebAddressStaysOutOfTheProgram(t *testing.T) {
	raw, err := os.ReadFile("duomu-extension.json")
	if err != nil {
		t.Fatal(err)
	}
	mirror, err := os.ReadFile("collie-extension.json")
	if err != nil || !bytes.Equal(raw, mirror) {
		t.Fatalf("the two manifests differ (%v)", err)
	}
	var manifest struct {
		Configuration struct {
			Properties map[string]struct {
				Default     any    `json:"default"`
				Description string `json:"description"`
				DuomuOnly   bool   `json:"x-collie-only"`
			} `json:"properties"`
		} `json:"configuration"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	field, ok := manifest.Configuration.Properties["web_url"]
	if !ok || field.Default != "" || !field.DuomuOnly || field.Description == "" {
		t.Fatalf("web_url = %+v, %v", field, ok)
	}

	reads, page, host := newFixtureHA(t), newFixtureHA(t), new(fixtureHost)
	authorizeFixture(t, fixtureApp(t, host, reads.url))
	config, _ := json.Marshal(map[string]string{"base_url": reads.url, "web_url": page.url})
	a := newApp(t.Context(), host, t.Log)
	t.Cleanup(a.close)
	params, _ := json.Marshal(map[string]any{"protocol": protocolVersion, "extension": map[string]string{"id": extensionID}, "config": json.RawMessage(config)})
	if _, failed := a.initialize(params); failed != nil {
		t.Fatal(failed)
	}
	waitUntil(t, func() bool { return a.status().State == "ok" }) // signed in as before
	page.mu.Lock()
	defer page.mu.Unlock()
	if len(page.requests) != 0 {
		t.Fatalf("the web address got %d requests", len(page.requests))
	}
}
