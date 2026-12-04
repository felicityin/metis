package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/metisl2/metis/internal/noderun"
)

func admin(ctx context.Context, out io.Writer, dir, method, path string) error {
	base, err := noderun.AdminURL(dir)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, method, base+path, nil) // #nosec G704 -- AdminURL fixes the loopback host; path contains only the operation and numeric heights.
	if err != nil {
		return err
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req) // #nosec G704 -- loopback management request with redirects disabled.
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		body, err := io.ReadAll(res.Body)
		return errors.Join(fmt.Errorf("%s: %s", res.Status, body), err)
	}
	_, err = io.Copy(out, res.Body)
	return err
}
