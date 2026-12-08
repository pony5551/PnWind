package util

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"

	log "github.com/pony5551/PnWind/core/pnlogrus"

	"github.com/pkg/errors"
	"github.com/valyala/fasthttp"
)

const (
	defaultHTTPDialTimeout    = 10 * time.Second
	defaultHTTPDNSTimeout     = 5 * time.Second
	defaultHTTPReqTimeout     = 30 * time.Second
	defaultHTTPMaxIdleConnDur = 30 * time.Second
	defaultHTTPMaxRespBody    = 10 * 1024 * 1024 // 10MB 响应体上限，防止上游大包导致 OOM
)

// cgnatPrefix RFC 6598 共享地址空间（100.64.0.0/10），常见于云厂商 VPC 内网与部分元数据服务（如 100.100.100.200）。
// thisNetPrefix RFC 1122 本网段（0.0.0.0/8），Linux 等系统可能将其路由至本机。
var (
	cgnatPrefix   = netip.MustParsePrefix("100.64.0.0/10")
	thisNetPrefix = netip.MustParsePrefix("0.0.0.0/8")
)

var (
	// httpclientobject 默认 HTTP 客户端：保持既有兼容行为（允许内网与本机调用），并设超时与 10MB 响应体上限。
	httpclientobject *fasthttp.Client
	// safeHTTPClient 带 SSRF 防护的 HTTP 客户端：经 SafeDial 拦截内网/环回/云元数据地址与 DNS Rebinding，
	// 供调用外部或用户可控 URL 时经 PnHttpGetSafe / PnHttpPostSafe 显式使用。
	safeHTTPClient *fasthttp.Client
)

func init() {
	defaultDialer := &fasthttp.TCPDialer{Concurrency: 0}
	httpclientobject = &fasthttp.Client{
		Dial: func(addr string) (net.Conn, error) {
			return defaultDialer.DialTimeout(addr, defaultHTTPDialTimeout)
		},
		ReadTimeout:         defaultHTTPReqTimeout,
		WriteTimeout:        defaultHTTPReqTimeout,
		MaxIdleConnDuration: defaultHTTPMaxIdleConnDur,
		MaxConnsPerHost:     10000,
		MaxResponseBodySize: defaultHTTPMaxRespBody,
	}
	safeHTTPClient = &fasthttp.Client{
		Dial:                SafeDial,
		ReadTimeout:         defaultHTTPReqTimeout,
		WriteTimeout:        defaultHTTPReqTimeout,
		MaxIdleConnDuration: defaultHTTPMaxIdleConnDur,
		MaxConnsPerHost:     10000,
		MaxResponseBodySize: defaultHTTPMaxRespBody,
	}
}

// isBlockedSSRFIP 判断目标 IP 是否属于禁止外联的受限网段（环回、私网、链路本地/云元数据、组播、未指定、0.0.0.0/8 与 CGNAT）。
func isBlockedSSRFIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		thisNetPrefix.Contains(addr) ||
		cgnatPrefix.Contains(addr)
}

// validateHTTPURL 校验请求 URL 并返回去空白后的规范地址：仅允许 http / https 协议且必须含非空主机名。
func validateHTTPURL(rawURL string) (string, error) {
	cleaned := strings.TrimSpace(rawURL)
	u, err := url.Parse(cleaned)
	if err != nil {
		return "", fmt.Errorf("无效的请求地址: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("仅允许 http 或 https 协议，禁止 %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return "", errors.New("请求地址缺少主机名")
	}
	return cleaned, nil
}

// SafeDial 带 SSRF 与 DNS Rebinding 防护的 TCP 拨号器：
// 1. 解析目标主机的全部 IP 地址，只要存在任意一个内网/环回/链路本地/云元数据/0.0.0.0/8/CGNAT IP 即直接拒绝；
// 2. 校验通过后在总超时预算（defaultHTTPDialTimeout）内直接拨号已校验的具体 IP，避免二次 DNS 解析遭遇 DNS Rebinding 绕过。
func SafeDial(addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("目标地址格式无效: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultHTTPDNSTimeout)
	defer cancel()

	var resolved []net.IP
	if ip := net.ParseIP(host); ip != nil {
		resolved = []net.IP{ip}
	} else {
		ipAddrs, lookupErr := net.DefaultResolver.LookupIPAddr(ctx, host)
		if lookupErr != nil {
			return nil, fmt.Errorf("解析主机 %q 失败: %w", host, lookupErr)
		}
		for _, ia := range ipAddrs {
			resolved = append(resolved, ia.IP)
		}
	}
	if len(resolved) == 0 {
		return nil, fmt.Errorf("主机 %q 未解析到任何 IP 地址", host)
	}
	for _, ip := range resolved {
		if isBlockedSSRFIP(ip) {
			return nil, fmt.Errorf("禁止访问内网或受限地址: %s", ip.String())
		}
	}

	dialCtx, dialCancel := context.WithTimeout(context.Background(), defaultHTTPDialTimeout)
	defer dialCancel()
	dialer := &net.Dialer{}
	var lastErr error
	for _, ip := range resolved {
		conn, dialErr := dialer.DialContext(dialCtx, "tcp", net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
		if dialCtx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

type PnHttpRespData struct {
	StatusCode int
	RespHead   []byte
	RespBody   []byte
}

// PnHttpPost 发送 HTTP POST 请求（保持默认兼容，允许请求可信内网地址；外部/用户可控 URL 请改用 PnHttpPostSafe）。
// 返回的 RespHead 与 RespBody 均为独立深拷贝，在 fasthttp.ReleaseResponse 归还池化对象后仍可长期、跨协程安全读取。
func PnHttpPost(Url string, ContentType string, ReqHeaders map[string]string, ReqBody []byte, respData *PnHttpRespData) error {
	return doFastHTTPPost(httpclientobject, Url, ContentType, ReqHeaders, ReqBody, respData)
}

// PnHttpPostSafe 发送带 SSRF 防护的 HTTP POST 请求（拦截环回、私网、云元数据、0.0.0.0/8 与 CGNAT 地址并防 DNS Rebinding）。
// 凡涉及外部回调、Webhook 或用户可输入 URL 的场景均应使用本函数。
func PnHttpPostSafe(Url string, ContentType string, ReqHeaders map[string]string, ReqBody []byte, respData *PnHttpRespData) error {
	return doFastHTTPPost(safeHTTPClient, Url, ContentType, ReqHeaders, ReqBody, respData)
}

func doFastHTTPPost(client *fasthttp.Client, Url string, ContentType string, ReqHeaders map[string]string, ReqBody []byte, respData *PnHttpRespData) error {
	if respData == nil {
		return errors.New("respData 不能为空")
	}
	cleanedURL, err := validateHTTPURL(Url)
	if err != nil {
		return err
	}
	if ContentType == "" {
		ContentType = "application/json"
	}
	req := fasthttp.AcquireRequest()
	defer fasthttp.ReleaseRequest(req)

	req.Header.SetContentType(ContentType)
	req.Header.SetMethod("POST")
	req.SetRequestURI(cleanedURL)
	req.SetBody(ReqBody)
	for k, v := range ReqHeaders {
		req.Header.Set(k, v)
	}

	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseResponse(resp)

	if err := client.DoTimeout(req, resp, defaultHTTPReqTimeout); err != nil {
		return err
	}

	return copyFastHTTPResp(resp, respData)
}

// PnHttpGet 发送 HTTP GET 请求（保持默认兼容，允许请求可信内网地址；外部/用户可控 URL 请改用 PnHttpGetSafe）。
// 返回的 RespHead 与 RespBody 均为独立深拷贝。
func PnHttpGet(Url string, ReqHeaders map[string]string, respData *PnHttpRespData) error {
	return doFastHTTPGet(httpclientobject, Url, ReqHeaders, respData)
}

// PnHttpGetSafe 发送带 SSRF 防护的 HTTP GET 请求（拦截环回、私网、云元数据、0.0.0.0/8 与 CGNAT 地址并防 DNS Rebinding）。
// 凡涉及外部回调、Webhook 或用户可输入 URL 的场景均应使用本函数。
func PnHttpGetSafe(Url string, ReqHeaders map[string]string, respData *PnHttpRespData) error {
	return doFastHTTPGet(safeHTTPClient, Url, ReqHeaders, respData)
}

func doFastHTTPGet(client *fasthttp.Client, Url string, ReqHeaders map[string]string, respData *PnHttpRespData) error {
	if respData == nil {
		return errors.New("respData 不能为空")
	}
	cleanedURL, err := validateHTTPURL(Url)
	if err != nil {
		return err
	}
	req := fasthttp.AcquireRequest()
	defer fasthttp.ReleaseRequest(req)

	req.Header.SetMethod("GET")
	req.SetRequestURI(cleanedURL)
	for k, v := range ReqHeaders {
		req.Header.Set(k, v)
	}

	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseResponse(resp)

	if err := client.DoTimeout(req, resp, defaultHTTPReqTimeout); err != nil {
		return err
	}

	return copyFastHTTPResp(resp, respData)
}

// copyFastHTTPResp 将池化 fasthttp.Response 的状态码、响应头与响应体深拷贝到 respData，
// 防止 ReleaseResponse 后缓冲区复用造成 Use-After-Release 与跨请求头污染。
func copyFastHTTPResp(resp *fasthttp.Response, respData *PnHttpRespData) error {
	respData.StatusCode = resp.StatusCode()
	respData.RespHead = bytes.Clone(resp.Header.Header())

	switch string(resp.Header.ContentEncoding()) {
	case "gzip":
		unGZData, err := UnGZipBytes(resp.Body())
		if err != nil {
			return errors.Wrap(err, "gzip 解压响应体失败")
		}
		respData.RespBody = unGZData
	default:
		respData.RespBody = bytes.Clone(resp.Body())
	}
	return nil
}

func HttpPost(url string, requestBody []byte) ([]byte, error) {
	ReqHeads := make(map[string]string)
	respData := PnHttpRespData{}

	err := PnHttpPost(url, "application/json", ReqHeads, requestBody, &respData)
	if err != nil {
		log.Errorln("HttpPost Error1:", url, err)
		return nil, err
	}

	if respData.StatusCode != 200 {
		err = errors.Errorf("响应失败,%d", respData.StatusCode)
		log.Errorln("HttpPost Error2:", url, err)
		return nil, err
	}

	return respData.RespBody, nil
}

func HttpPostEx(url string, ContentType string, ReqHeads map[string]string, requestBody []byte) ([]byte, error) {
	respData := PnHttpRespData{}

	err := PnHttpPost(url, ContentType, ReqHeads, requestBody, &respData)
	if err != nil {
		log.Errorln("HttpPost Error1:", url, err)
		return nil, err
	}

	if respData.StatusCode != 200 {
		err = errors.Errorf("响应失败,%d", respData.StatusCode)
		log.Errorln("HttpPost Error2:", url, err)
		return nil, err
	}

	return respData.RespBody, nil
}
