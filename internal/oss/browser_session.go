package oss

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/mamamate/aliyun-cli-toolkit/internal/media"
	"github.com/mamamate/aliyun-cli-toolkit/internal/profile"
)

const formLifetime = 10 * time.Minute

// Browser sessions never apply to stat, resolve, list, delete or server uploads.
func (c *Client) browserRole(ctx context.Context, key, acl string, writing bool) (*stsCreds, error) {
	condition := &policyCondition{StringEquals: map[string]string{"oss:x-oss-object-acl": acl}}
	if c.UploadPrefix == "" {
		if !writing {
			return c.assumeObjectRole("oss:GetObject", key)
		}
		p, err := buildScopedObjectPolicy(c.prof.Bucket, "oss:PutObject", key, condition)
		if err != nil {
			return nil, err
		}
		return c.assumeRole(p)
	}
	// The caller must name the direct parent, never an ancestor or a wildcard.
	at := strings.LastIndexByte(key, '/')
	if media.ValidateObjectInput(key) != nil || at < 1 || at == len(key)-1 || strings.Contains(key, "//") || key[:at+1] != c.UploadPrefix || c.prof.SigningMode != "" {
		return nil, errors.New("invalid browser session scope")
	}
	resource := []string{"acs:oss:*:*:" + c.prof.Bucket + "/" + c.UploadPrefix + "*"}
	p, err := encodePolicy(
		policyStatement{Effect: "Allow", Action: []string{"oss:PutObject"}, Resource: resource, Condition: condition},
		policyStatement{Effect: "Allow", Action: []string{"oss:GetObject"}, Resource: resource},
	)
	if err != nil {
		return nil, err
	}
	// Leave the full form lifetime available even if the user starts uploading later.
	remaining := time.Minute
	if writing {
		remaining += formLifetime
	}
	return c.cachedBrowserRole(ctx, p, remaining)
}

type sessionEntry struct {
	ID, Secret, Token string
	Expiration        time.Time
}

func (c *Client) cachedBrowserRole(ctx context.Context, policy string, remaining time.Duration) (*stsCreds, error) {
	fresh := func() (*stsCreds, error) {
		creds, err := c.assumeRole(policy)
		if err != nil {
			return nil, err
		}
		if !creds.expires.After(time.Now().Add(remaining)) {
			return nil, errors.New("insufficient STS lifetime")
		}
		return creds, nil
	}
	// Bind reuse to the entire profile (including credential rotation) and effective policy.
	identity, _ := json.Marshal([]any{c.prof, policy})
	name := fmt.Sprintf("%x", sha256.Sum256(identity))
	home, err := profile.ConfigDir()
	if err != nil {
		return fresh()
	}
	dir := filepath.Join(home, "browser-sts")
	if os.MkdirAll(dir, 0700) != nil {
		return fresh()
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return fresh()
	}
	path := filepath.Join(dir, name+".json")
	if hit := readSession(path, remaining); hit != nil {
		return hit, nil
	}

	// A fixed set of lock files keeps lock names stable across atomic replacements.
	lock := flock.New(filepath.Join(dir, name[:2]+".lock"), flock.SetPermissions(0600))
	locked, err := lock.TryLockContext(ctx, 20*time.Millisecond)
	if err != nil || !locked {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return fresh()
	}
	defer lock.Unlock()
	if hit := readSession(path, remaining); hit != nil {
		return hit, nil
	}
	creds, err := fresh()
	if err != nil {
		return nil, err
	}
	// A read-only or full cache must not turn successful STS calls into upload failures.
	storeSession(dir, path, creds)
	return creds, nil
}

func readSession(path string, remaining time.Duration) *stsCreds {
	raw, err := os.ReadFile(path)
	var v sessionEntry
	if err != nil || json.Unmarshal(raw, &v) != nil || v.ID == "" || v.Secret == "" || v.Token == "" || !v.Expiration.After(time.Now().Add(remaining)) {
		return nil
	}
	return &stsCreds{ak: v.ID, sk: v.Secret, token: v.Token, expires: v.Expiration}
}

func storeSession(dir, path string, c *stsCreds) {
	f, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(sessionEntry{c.ak, c.sk, c.token, c.expires})
	if closeErr := f.Close(); err == nil && closeErr == nil {
		_ = os.Rename(f.Name(), path)
	}
}
