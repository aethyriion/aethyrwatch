// Package backups lets an agent put one backup in the bucket, and nothing else.
package backups

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aethyriion/aethyrwatch/panel/internal/config"
	"github.com/aethyriion/aethyrwatch/panel/internal/wire"
)

const (
	ticketLife = time.Hour
	maxSize    = 512 << 20 // room for 100 000 accounts: a stored file cannot be deleted for 30 days
)

// Bucket is an S3 bucket.
type Bucket struct {
	Store config.BackupStore
	HTTP  *http.Client
	Now   func() time.Time
}

// ErrStored means that the bucket has a file of that name already.
var ErrStored = errors.New("a backup of that name is stored already")

const hashHeader = "x-amz-meta-sha256"

var fileHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

var fileName = regexp.MustCompile(`^([a-z][a-z0-9-]{1,30})-(\d{8}T\d{6}Z)\.tar\.gz\.age$`)

// CheckName accepts only a backup of this very server.
func CheckName(server, name string) error {
	m := fileName.FindStringSubmatch(name)
	if m == nil || m[1] != server {
		return errors.New("that is not the name of a backup of this server")
	}
	if _, err := time.Parse("20060102T150405Z", m[2]); err != nil {
		return errors.New("the backup's name has no valid time")
	}
	return nil
}

// Ticket makes an address that takes this one file for an hour. The bucket itself refuses to replace a file: the header
// If-None-Match is part of what is signed, and so is the file's hash, which stays with the file. When there is a file already, the
// ticket has its hash beside the error, so that an agent can tell its own backup from another one.
func (b *Bucket) Ticket(ctx context.Context, server string, f wire.BackupFile) (wire.Ticket, error) {
	if b.Store.Endpoint == "" {
		return wire.Ticket{}, errors.New("the panel has no backup store")
	}
	if err := CheckName(server, f.Name); err != nil {
		return wire.Ticket{}, err
	}
	if f.Size <= 0 || f.Size > maxSize {
		return wire.Ticket{}, fmt.Errorf("the backup has %d bytes, and the panel takes 1 to %d", f.Size, maxSize)
	}
	sum := strings.ToLower(f.SHA256)
	if !fileHash.MatchString(sum) {
		return wire.Ticket{}, errors.New("the backup's SHA-256 is not valid")
	}
	key := "servers/" + server + "/" + f.Name
	there, stored, err := b.exists(ctx, key)
	if err != nil {
		return wire.Ticket{}, err
	}
	if there {
		return wire.Ticket{Stored: stored}, ErrStored
	}
	headers := map[string]string{"If-None-Match": "*", hashHeader: sum}
	signed := maps.Clone(headers)
	signed["Content-Length"] = strconv.FormatInt(f.Size, 10)
	return wire.Ticket{URL: b.sign(http.MethodPut, key, signed, ticketLife), Headers: headers}, nil
}

// exists looks for a file, and gives the hash that was stored with it, if there is one.
func (b *Bucket) exists(ctx context.Context, key string) (there bool, sum string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, b.sign(http.MethodHead, key, nil, time.Minute), nil)
	if err != nil {
		return false, "", errors.New("the backup store's address is not valid")
	}
	res, err := b.HTTP.Do(req)
	if err != nil {
		return false, "", errors.New("the backup store does not answer") // the error would show the signed address
	}
	res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		if sum = strings.ToLower(res.Header.Get(hashHeader)); !fileHash.MatchString(sum) {
			sum = ""
		}
		return true, sum, nil
	case http.StatusNotFound:
		return false, "", nil
	}
	return false, "", fmt.Errorf("the backup store answered %d", res.StatusCode)
}

// sign makes a presigned address (AWS Signature Version 4) for one object.
func (b *Bucket) sign(method, key string, headers map[string]string, life time.Duration) string {
	u, _ := url.Parse(b.Store.Endpoint)
	now := b.Now().UTC()
	day, stamp := now.Format("20060102"), now.Format("20060102T150405Z")
	scope := day + "/auto/s3/aws4_request"

	all := map[string]string{"host": u.Host}
	for k, v := range headers {
		all[strings.ToLower(k)] = v
	}
	var names []string
	for k := range all {
		names = append(names, k)
	}
	slices.Sort(names)
	var lines strings.Builder
	for _, k := range names {
		lines.WriteString(k + ":" + all[k] + "\n")
	}
	signed := strings.Join(names, ";")

	// Encode sorts by name, as the signature wants. No value here has a space, which is where its rules differ from Encode's.
	query := url.Values{"X-Amz-Algorithm": {"AWS4-HMAC-SHA256"}, "X-Amz-Credential": {b.Store.KeyID + "/" + scope}, "X-Amz-Date": {stamp},
		"X-Amz-Expires": {strconv.Itoa(int(life.Seconds()))}, "X-Amz-SignedHeaders": {signed}}.Encode()
	path := "/" + b.Store.Bucket + "/" + key // only letters, digits, "-", "." and "/": nothing to escape
	canonical := strings.Join([]string{method, path, query, lines.String(), signed, "UNSIGNED-PAYLOAD"}, "\n")
	hash := sha256.Sum256([]byte(canonical))
	text := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(hash[:])

	k := []byte("AWS4" + string(b.Store.Key))
	for _, part := range []string{day, "auto", "s3", "aws4_request", text} {
		h := hmac.New(sha256.New, k)
		h.Write([]byte(part))
		k = h.Sum(nil)
	}
	return b.Store.Endpoint + path + "?" + query + "&X-Amz-Signature=" + hex.EncodeToString(k)
}
