package images_test

import (
	"testing"

	"github.com/aethyriion/aethyrwatch/panel/internal/fake"
	"github.com/aethyriion/aethyrwatch/panel/internal/images"
)

const base = `{"schema":1,"version":"v1.0.8","from":"v1.0.7","sign_in":{"magic":"OWS3","protocol":1,"kinds":{"a":1},"code":"c1"},"pack":{"sha256":"p1","ready":true}}`

func image(id, label string) *images.Image {
	return &images.Image{Digest: fake.Digest(id), Label: images.ParseLabel(label)}
}

// Catches: an update that would lock players out shown as harmless.
func TestLauncher(t *testing.T) {
	for name, tc := range map[string]struct{ label, want string }{
		"patch":            {`{"schema":1,"version":"v1.0.9","from":"v1.0.8","sign_in":{"magic":"OWS3","protocol":1,"kinds":{"a":1},"code":"c1"},"pack":{"ready":true}}`, "keep"},
		"minor":            {`{"schema":1,"version":"v1.1.0","from":"v1.0.8","sign_in":{"magic":"OWS3","protocol":1,"kinds":{"a":1},"code":"c1"},"pack":{"ready":true}}`, "warn"},
		"code":             {`{"schema":1,"version":"v1.1.0","from":"v1.0.8","sign_in":{"magic":"OWS3","protocol":1,"kinds":{"a":1},"code":"c2"},"pack":{"ready":true}}`, "try"},
		"protocol":         {`{"schema":1,"version":"v1.0.9","from":"v1.0.8","sign_in":{"magic":"OWS3","protocol":2,"kinds":{"a":1},"code":"c2"},"pack":{"ready":true}}`, "new"},
		"kinds":            {`{"schema":1,"version":"v1.0.9","from":"v1.0.8","sign_in":{"magic":"OWS3","protocol":1,"kinds":{"a":1,"b":2},"code":"c1"},"pack":{"ready":true}}`, "new"},
		"magic":            {`{"schema":1,"version":"v1.0.9","from":"v1.0.8","sign_in":{"magic":"OWS4","protocol":1,"kinds":{"a":1},"code":"c1"},"pack":{"ready":true}}`, "new"},
		"protocol unknown": {`{"schema":1,"version":"v1.0.9","from":"v1.0.8","sign_in":{"magic":"OWS3","protocol":null,"kinds":{"a":1},"code":"c1"},"pack":{"ready":true}}`, "new"},
		"kinds unknown":    {`{"schema":1,"version":"v1.0.9","from":"v1.0.8","sign_in":{"magic":"OWS3","protocol":1,"kinds":null,"code":"c1"},"pack":{"ready":true}}`, "new"},
		"nothing":          {`{"schema":1,"version":"v1.0.9","pack":{"ready":true}}`, "new"},
	} {
		if got := images.Compare(image("aaaaaaa", base), image("bbbbbbb", tc.label)); got.Launcher != tc.want || !got.Usable || got.Blocked != "" {
			t.Errorf("%s: %+v, want %s", name, got, tc.want)
		}
	}
	if got := images.Compare(image("aaaaaaa", ""), image("bbbbbbb", base)); got.Launcher != "new" {
		t.Error("a running image without a label must count as unknown")
	}
}

func TestSummary(t *testing.T) {
	old := image("aaaaaaa", base)
	u := images.Compare(old, image("bbbbbbb", `{"schema":1,"version":"v1.2.0","from":"v1.1.0","changes":[{"key":"ports","what":"Ports","result":"changed","detail":"x"}],"pack":{"sha256":null,"ready":false,"problem":"no pack"}}`))
	if u.Blocked != "no pack" || u.Skipped != "v1.1.0" || len(u.Changes) != 1 || u.ID != "bbbbbbb" || u.Running != "v1.0.8" {
		t.Errorf("%+v", u)
	}
	// Our own packaging alone: the label still has the list of the last import, which is no news.
	if u := images.Compare(old, image("bbbbbbb", base)); !u.Same || len(u.Changes) != 0 || u.Launcher != "keep" || u.NewPack {
		t.Errorf("%+v", u)
	}
	for _, label := range []string{"", "{", `{"schema":2,"version":"v2"}`, `{"schema":1}`} {
		if u := images.Compare(old, image("bbbbbbb", label)); u.Usable {
			t.Errorf("the label %q must not be usable", label)
		}
	}
}
