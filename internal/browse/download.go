package browse

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"
)

const linkDownloadLimit = 64 << 20

// DownloadLink shares the isolated browser's public-only dialer and redirect
// policy. Do not use the logged-in browser, a system proxy, or a cookie jar.
func DownloadLink(ctx context.Context, address string, dst io.Writer) (int64, error) {
	client := publicAssetClient()
	client.Timeout = 90 * time.Second
	return downloadLink(ctx, client, address, dst, linkDownloadLimit)
}
func downloadLink(ctx context.Context, client *http.Client, address string, dst io.Writer, limit int64) (int64, error) {
	u, e := Address(address)
	if e != nil {
		return 0, e
	}
	u.Fragment = ""
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if e != nil {
		return 0, ErrAddress
	}
	req.Header.Set("Accept", "*/*")
	response, e := client.Do(req)
	if e != nil {
		return 0, errors.New("无法从公网读取资源")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return 0, errors.New("资源传输失败")
	}
	if response.ContentLength > limit {
		return 0, errors.New("链接文件超过 64 MiB")
	}
	n, e := io.Copy(dst, io.LimitReader(response.Body, limit+1))
	if n > limit {
		return 0, errors.New("链接文件超过 64 MiB")
	}
	if e != nil || response.ContentLength >= 0 && response.ContentLength != n {
		return 0, errors.New("资源传输失败")
	}
	return n, nil
}
