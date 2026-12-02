package dav

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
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
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("dav: reading PROPPATCH response: %w", err)
	}
	var ms struct {
		Responses []struct {
			Propstats []struct {
				Status string `xml:"status"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	if err := xml.Unmarshal(data, &ms); err != nil {
		return fmt.Errorf("dav: PROPPATCH %s: unexpected answer: %w", rel, err)
	}
	for _, r := range ms.Responses {
		for _, ps := range r.Propstats {
			if statusOK(ps.Status) {
				continue
			}
			if strings.Contains(ps.Status, " 403") {
				return fmt.Errorf("dav: PROPPATCH %s: the server refused the favorite flag: %w", rel, odraz.ErrPermission)
			}
			return fmt.Errorf("dav: PROPPATCH %s: the server does not support favorites (%s): %w", rel, strings.TrimSpace(ps.Status), odraz.ErrUnsupported)
		}
	}
	return nil
}
