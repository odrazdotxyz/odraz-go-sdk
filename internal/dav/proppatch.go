package dav

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
)

const favoriteBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propertyupdate xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:set><d:prop><oc:favorite>%s</oc:favorite></d:prop></d:set></d:propertyupdate>`

// SetFavorite sets or clears the user's favorite flag (oc:favorite) of a path relative to the base. A server that
// does not know the property answers with a failing propstat, which is odraz.ErrUnsupported; refusing it is
// odraz.ErrPermission.
func (c *Client) SetFavorite(ctx context.Context, rel string, on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	body := fmt.Sprintf(favoriteBody, v)
	h := http.Header{}
	h.Set("Content-Type", "application/xml; charset=utf-8")
	resp, err := c.Do(ctx, Request{Method: "PROPPATCH", Path: rel, Header: h, Expect: ExpectXML, Body: bytes.NewReader([]byte(body)), Length: int64(len(body))})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMultiStatus {
		return fmt.Errorf("dav: PROPPATCH %s: HTTP %d is not the answer of a server that set the property: %w", rel, resp.StatusCode, odraz.ErrUnsupported)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("dav: reading PROPPATCH response: %w", err)
	}
	var ms struct {
		Responses []struct {
			Status    string `xml:"status"`
			Propstats []struct {
				Status string `xml:"status"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	if err := xml.Unmarshal(data, &ms); err != nil {
		return fmt.Errorf("dav: PROPPATCH %s: unexpected answer: %v: %w", rel, err, odraz.ErrUnsupported)
	}
	// Success is a propstat that says 2xx, and nothing that says otherwise.
	proved := false
	for _, r := range ms.Responses {
		statuses := []string{}
		if strings.TrimSpace(r.Status) != "" {
			statuses = append(statuses, r.Status)
		}
		for _, ps := range r.Propstats {
			statuses = append(statuses, ps.Status)
		}
		for _, st := range statuses {
			switch code := statusCode(st); {
			case code >= 200 && code < 300:
				proved = proved || len(r.Propstats) > 0
			case code == http.StatusForbidden:
				return fmt.Errorf("dav: PROPPATCH %s: the server refused the favorite flag: %w", rel, odraz.ErrPermission)
			default:
				return fmt.Errorf("dav: PROPPATCH %s: the server did not set the favorite flag (%s): %w", rel, strings.TrimSpace(st), odraz.ErrUnsupported)
			}
		}
	}
	if !proved {
		return fmt.Errorf("dav: PROPPATCH %s: the server did not confirm the favorite flag: %w", rel, odraz.ErrUnsupported)
	}
	return nil
}

// statusCode reads the code of "HTTP/1.1 200 OK"; 0 if there is none.
func statusCode(s string) int {
	f := strings.Fields(s)
	if len(f) < 2 {
		return 0
	}
	n, err := strconv.Atoi(f[1])
	if err != nil {
		return 0
	}
	return n
}
