package oss

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBrowserSessionSharedByConcurrentClients(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ALIYUN_MEDIA_CLI_HOME", dir)
	c, record := newProtocolTestClient(t, http.NotFoundHandler())
	const prefix = "provider-media/tenant/profile/gallery/"
	c.UploadPrefix = prefix
	ctx := context.Background()
	var group sync.WaitGroup
	for i := range 16 {
		group.Go(func() {
			key := fmt.Sprintf("%s%d.jpg", prefix, i)
			f, err := c.SignBrowserUpload(ctx, key, "image/jpeg", 60, false)
			if err != nil {
				t.Error(err)
				return
			}
			b, _ := base64.StdEncoding.DecodeString(f.Fields["policy"])
			if !strings.Contains(string(b), `["eq","$key","`+key+`"]`) || f.Fields["x-oss-forbid-overwrite"] != "true" {
				t.Error("form no longer scoped to file")
			}
		})
	}
	group.Wait()
	// Separate SDK client with the same profile, as in the next CLI invocation.
	next, reads := newProtocolTestClient(t, http.NotFoundHandler())
	next.prof = c.prof
	next.UploadPrefix = prefix
	next.ossClientOptions = c.ossClientOptions
	if _, err := next.InspectBrowserUpload(ctx, prefix+"1.jpg"); err != nil {
		t.Fatal(err)
	}
	policies, _ := record.snapshot()
	other, _ := reads.snapshot()
	if len(policies) != 1 || len(other) != 0 {
		t.Fatalf("STS requests %d + %d", len(policies), len(other))
	}
	var p sessionPolicy
	if json.Unmarshal([]byte(policies[0]), &p) != nil || len(p.Statement) != 2 {
		t.Fatal("expected read and write statements")
	}
	for i, action := range []string{"oss:PutObject", "oss:GetObject"} {
		s := p.Statement[i]
		if len(s.Action) != 1 || s.Action[0] != action || len(s.Resource) != 1 || s.Resource[0] != "acs:oss:*:*:component-bucket/"+prefix+"*" {
			t.Fatal("wrong scope")
		}
	}
	if p.Statement[0].Condition.StringEquals["oss:x-oss-object-acl"] != "default" || p.Statement[1].Condition != nil {
		t.Fatal("ACL condition must apply only to writes")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "browser-sts", "*.json"))
	if len(files) != 1 {
		t.Fatal("one entry expected")
	}
	file := files[0]
	info, _ := os.Stat(file)
	if info.Mode().Perm() != 0600 {
		t.Fatal("cache permissions")
	}
	for _, ttl := range []time.Duration{4 * time.Minute, -time.Minute, 0} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var entry map[string]any
		if err = json.Unmarshal(raw, &entry); err != nil {
			t.Fatal(err)
		}
		entry["Expiration"] = time.Now().Add(ttl)
		raw, _ = json.Marshal(entry)
		if ttl == 0 {
			raw = []byte("torn")
		}
		if err = os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if ttl > 0 {
			if _, err := c.InspectBrowserUpload(ctx, prefix+"1.jpg"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := c.SignBrowserUpload(ctx, prefix+"next.jpg", "image/jpeg", 60, false); err != nil {
			t.Fatal(err)
		}
	}
	if ps, _ := record.snapshot(); len(ps) != 4 {
		t.Fatalf("expected one refresh per case, got %d calls", len(ps))
	}
}

func TestBrowserSessionIsolation(t *testing.T) {
	t.Setenv("ALIYUN_MEDIA_CLI_HOME", t.TempDir())
	c, r := newProtocolTestClient(t, http.NotFoundHandler())
	ctx := context.Background()
	for _, bad := range []string{"/", "a", "a/../", "a/*/", "a/", "a//"} {
		c.UploadPrefix = bad
		if _, err := c.SignBrowserUpload(ctx, "a/b/key.jpg", "image/jpeg", 32, false); err == nil {
			t.Errorf("accepted prefix %q", bad)
		}
	}
	if ps, _ := r.snapshot(); len(ps) != 0 {
		t.Fatal("invalid prefix reached STS")
	}
	for _, prefix := range []string{"t/p/gallery/", "t/q/gallery/", "u/p/gallery/", "t/p/health/", "t/p/gallery/"} {
		c.UploadPrefix = prefix
		if _, err := c.SignBrowserUpload(ctx, prefix+"a.jpg", "image/jpeg", 32, false); err != nil {
			t.Fatal(err)
		}
	}
	c.InspectPrivate = true
	if _, err := c.SignBrowserUpload(ctx, c.UploadPrefix+"b.jpg", "image/jpeg", 32, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.InspectBrowserUpload(ctx, c.UploadPrefix+"b.jpg"); err != nil {
		t.Fatal(err)
	}
	c.prof.AccessKeySecret = "rotated-fixture"
	if _, err := c.InspectBrowserUpload(ctx, c.UploadPrefix+"b.jpg"); err != nil {
		t.Fatal(err)
	}
	ps, _ := r.snapshot()
	if len(ps) != 6 || !strings.Contains(ps[4], `"oss:x-oss-object-acl":"private"`) {
		t.Fatalf("wrong session count or ACL, got %d", len(ps))
	}
}

func TestBrowserSessionStorageUnavailableAndMissingExpiry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ALIYUN_MEDIA_CLI_HOME", dir)
	c, r := newProtocolTestClient(t, http.NotFoundHandler())
	c.UploadPrefix = "gallery/"
	ctx := context.Background()
	path := filepath.Join(dir, "browser-sts")
	if err := os.WriteFile(path, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := c.SignBrowserUpload(ctx, "gallery/test.jpg", "image/jpeg", 60, false); err != nil {
			t.Fatal(err)
		}
	}
	if ps, _ := r.snapshot(); len(ps) != 2 {
		t.Fatal("cache unavailable should still sign")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{}`, `{"Credentials":{"AccessKeyId":"a","AccessKeySecret":"b","SecurityToken":"c"}}`} {
		broken, _ := newProtocolTestClientWithSTSBody(t, body, http.NotFoundHandler())
		broken.UploadPrefix = c.UploadPrefix
		if _, err := broken.SignBrowserUpload(ctx, "gallery/test.jpg", "image/jpeg", 60, false); err == nil {
			t.Fatal("incomplete STS response")
		}
	}
	if entries, _ := filepath.Glob(filepath.Join(path, "*.json")); len(entries) != 0 {
		t.Fatal("cached invalid response")
	}
}
