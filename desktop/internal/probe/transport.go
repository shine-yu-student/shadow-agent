package probe

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type proxyKey struct{}

// The transport is per connection. Changes in the settings dialog never mutate
// http.DefaultTransport or the environment of project programs.
func WithProxy(ctx context.Context, mode, address string) (context.Context, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	switch mode {
	case "system":
	case "direct":
		t.Proxy = nil
	case "manual":
		u, e := url.Parse(address)
		if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.Path != "" && u.Path != "/" || strings.ContainsAny(address, " \r\n\t#") || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") {
			return nil, errors.New("请输入 HTTP、HTTPS 或 SOCKS5 代理地址，不含账号、密码或路径")
		}
		if p, e := strconv.Atoi(u.Port()); e != nil || p < 1 || p > 65535 {
			return nil, errors.New("请填写有效的代理端口")
		}
		t.Proxy = http.ProxyURL(u)
	default:
		return nil, errors.New("未知代理模式")
	}
	return context.WithValue(ctx, proxyKey{}, t), nil
}
func Transport(ctx context.Context) http.RoundTripper {
	if t, ok := ctx.Value(proxyKey{}).(*http.Transport); ok {
		return t
	}
	return http.DefaultTransport.(*http.Transport).Clone()
}
