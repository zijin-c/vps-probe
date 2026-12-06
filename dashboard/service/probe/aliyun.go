package probe

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-json"

	"github.com/nezhahq/nezha/model"
	"github.com/nezhahq/nezha/service/singleton"
)

const (
	defaultAliyunRegion          = "cn-hongkong"
	defaultAliyunBillingEndpoint = "business.ap-southeast-1.aliyuncs.com"
	defaultAliyunCDTEndpoint     = "cdt.aliyuncs.com"
	defaultAliyunCDTFreeGB       = 200.0
	defaultAliyunIntervalMin     = 30
	aliyunCacheFile              = "probe-aliyun.json"
)

// AliyunConf 控制阿里云只读 API 集成。AccessKey 仅存储在 data/probe.yaml（0600），
// 绝不回显给前端，也不暴露给前台访客。
type AliyunConf struct {
	Enabled           bool              `yaml:"enabled"`
	AccessKeyID       string            `yaml:"access_key_id"`
	AccessKeySecret   string            `yaml:"access_key_secret"`
	Regions           []string          `yaml:"regions"`
	InstanceIDs       []string          `yaml:"instance_ids"`
	BillingEndpoint   string            `yaml:"billing_endpoint"`
	CDTFreeGB         float64           `yaml:"cdt_free_gb"`
	IntervalMinutes   int               `yaml:"interval_minutes"`
	CDTAlertPercents  []int             `yaml:"cdt_alert_percents"`
	BalanceAlertBelow float64           `yaml:"balance_alert_below"`
	ExposeTraffic     bool              `yaml:"expose_traffic"`
	Bindings          map[string]uint64 `yaml:"bindings"`
}

// AliyunECSInstance 是精简后的 ECS 实例信息。
type AliyunECSInstance struct {
	InstanceID       string   `json:"instance_id"`
	InstanceName     string   `json:"instance_name"`
	RegionID         string   `json:"region_id"`
	ZoneID           string   `json:"zone_id"`
	Status           string   `json:"status"`
	InstanceType     string   `json:"instance_type"`
	CPU              int      `json:"cpu"`
	MemoryMB         int      `json:"memory_mb"`
	OSName           string   `json:"os_name"`
	ChargeType       string   `json:"charge_type"`
	ExpiredTime      string   `json:"expired_time"`
	CreationTime     string   `json:"creation_time"`
	PublicIPs        []string `json:"public_ips"`
	BandwidthOutMbps int      `json:"bandwidth_out_mbps"`
	// 展示时动态补全的探针服务器绑定信息
	ServerID    uint64 `json:"server_id,omitempty"`
	ServerName  string `json:"server_name,omitempty"`
	AutoMatched bool   `json:"auto_matched,omitempty"`
}

// AliyunBalance 是账户可用余额摘要。
type AliyunBalance struct {
	AvailableAmount     float64 `json:"available_amount"`
	AvailableAmountRaw  string  `json:"available_amount_raw"`
	AvailableCashAmount string  `json:"available_cash_amount"`
	CreditAmount        string  `json:"credit_amount"`
	Currency            string  `json:"currency"`
}

// AliyunBillItem 是本月账单里的单个产品汇总行。
type AliyunBillItem struct {
	ProductCode   string  `json:"product_code"`
	ProductName   string  `json:"product_name"`
	ProductDetail string  `json:"product_detail"`
	PretaxAmount  float64 `json:"pretax_amount"`
	PaymentAmount float64 `json:"payment_amount"`
	Currency      string  `json:"currency"`
}

// AliyunBillOverview 是本月账单概览。
type AliyunBillOverview struct {
	BillingCycle      string           `json:"billing_cycle"`
	Currency          string           `json:"currency"`
	TotalPretax       float64          `json:"total_pretax"`
	TotalPayment      float64          `json:"total_payment"`
	TotalCoupon       float64          `json:"total_coupon"`
	TotalOutstanding  float64          `json:"total_outstanding"`
	Items             []AliyunBillItem `json:"items"`
}

// AliyunCDTDetail 是 CDT 接口返回的按地域/线路汇总明细。
type AliyunCDTDetail struct {
	BusinessRegionID string `json:"business_region_id"`
	ISPType          string `json:"isp_type"`
	TrafficBytes     int64  `json:"traffic_bytes"`
	NonMainland      bool   `json:"non_mainland"`
}

// AliyunCDTUsage 是 CDT 本月公网流量汇总。
// 非中国内地（含 cn-hongkong 及海外地域）共享 200 GB 免费公网出站额度。
type AliyunCDTUsage struct {
	BillingCycle     string            `json:"billing_cycle"`
	FreeGB           float64           `json:"free_gb"`
	LimitBytes       int64             `json:"limit_bytes"`
	NonMainlandBytes int64             `json:"non_mainland_bytes"`
	MainlandBytes    int64             `json:"mainland_bytes"`
	TotalBytes       int64             `json:"total_bytes"`
	RemainingBytes   int64             `json:"remaining_bytes"`
	UsedPercent      float64           `json:"used_percent"`
	Details          []AliyunCDTDetail `json:"details"`
}

// AliyunSnapshot 是最近一次从阿里云拉取的完整快照。
type AliyunSnapshot struct {
	UpdatedAt time.Time           `json:"updated_at"`
	Instances []AliyunECSInstance `json:"instances"`
	Balance   *AliyunBalance      `json:"balance,omitempty"`
	Bill      *AliyunBillOverview `json:"bill,omitempty"`
	CDT       *AliyunCDTUsage     `json:"cdt,omitempty"`
	Errors    map[string]string   `json:"errors,omitempty"`
}

// AliyunPublicTrafficEntry 是提供给前台卡片的最小流量对象（不含任何敏感信息）。
type AliyunPublicTrafficEntry struct {
	Used  int64     `json:"used"`
	Limit int64     `json:"limit"`
	From  time.Time `json:"from"`
	To    time.Time `json:"to"`
	Rule  string    `json:"rule"`
}

var (
	aliyunMu       sync.RWMutex
	aliyunSnap     *AliyunSnapshot
	aliyunRefreshM sync.Mutex
	aliyunHTTP     = &http.Client{Timeout: 25 * time.Second}
)

func maskAccessKeyID(ak string) string {
	ak = strings.TrimSpace(ak)
	if ak == "" {
		return ""
	}
	if len(ak) <= 8 {
		return "****"
	}
	return ak[:4] + "****" + ak[len(ak)-4:]
}

// aliyunPercentEncode 实现阿里云 RPC v1 规范的百分号编码：
// 空格 -> %20，* -> %2A，~ 保持不编码。
func aliyunPercentEncode(s string) string {
	enc := url.QueryEscape(s)
	enc = strings.ReplaceAll(enc, "+", "%20")
	enc = strings.ReplaceAll(enc, "*", "%2A")
	enc = strings.ReplaceAll(enc, "%7E", "~")
	return enc
}

func randomNonce() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// aliyunSignRPC 计算阿里云 RPC 1.0 (HMAC-SHA1) 签名并返回完整查询串。
func aliyunSignRPC(method string, params map[string]string, accessKeySecret string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte('&')
		}
		sb.WriteString(aliyunPercentEncode(k))
		sb.WriteByte('=')
		sb.WriteString(aliyunPercentEncode(params[k]))
	}
	canonical := sb.String()
	stringToSign := strings.ToUpper(method) + "&" + aliyunPercentEncode("/") + "&" + aliyunPercentEncode(canonical)

	mac := hmac.New(sha1.New, []byte(accessKeySecret+"&"))
	_, _ = mac.Write([]byte(stringToSign))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return canonical + "&Signature=" + aliyunPercentEncode(sig)
}

func aliyunCall(ctx context.Context, endpoint, version, action, ak, sk string, extra map[string]string, out any) error {
	endpoint = strings.TrimSpace(endpoint)
	endpoint = strings.TrimPrefix(endpoint, "https://")
	endpoint = strings.TrimPrefix(endpoint, "http://")
	endpoint = strings.TrimRight(endpoint, "/")
	if endpoint == "" {
		return errors.New("阿里云接口地址为空")
	}

	params := map[string]string{
		"Format":           "JSON",
		"Version":          version,
		"AccessKeyId":      ak,
		"SignatureMethod":  "HMAC-SHA1",
		"Timestamp":        time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"SignatureVersion": "1.0",
		"SignatureNonce":   randomNonce(),
		"Action":           action,
	}
	for k, v := range extra {
		if v != "" {
			params[k] = v
		}
	}

	rawQuery := aliyunSignRPC(http.MethodGet, params, sk)
	reqURL := "https://" + endpoint + "/?" + rawQuery

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return err
	}
	resp, err := aliyunHTTP.Do(req)
	if err != nil {
		// 脱敏，确保错误信息里不出现任何查询参数
		return fmt.Errorf("%s 请求失败: %v", action, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}

	var apiErr struct {
		Code    string `json:"Code"`
		Message string `json:"Message"`
	}
	if resp.StatusCode >= 400 {
		if json.Unmarshal(body, &apiErr) == nil && apiErr.Code != "" {
			return fmt.Errorf("%s (%s): %s", action, apiErr.Code, apiErr.Message)
		}
		return fmt.Errorf("%s HTTP %d", action, resp.StatusCode)
	}
	if json.Unmarshal(body, &apiErr) == nil && apiErr.Code != "" && !strings.EqualFold(apiErr.Code, "Success") && !strings.EqualFold(apiErr.Code, "200") {
		return fmt.Errorf("%s (%s): %s", action, apiErr.Code, apiErr.Message)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("%s 解析响应失败: %w", action, err)
		}
	}
	return nil
}

func parseAliyunAmount(raw string) float64 {
	s := strings.TrimSpace(strings.ReplaceAll(raw, ",", ""))
	if s == "" {
		return 0
	}
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

// isAliyunNonMainlandRegion 判断 CDT 地域是否属于非中国内地（享受 200 GB/月 共享免费额度）。
// 中国内地地域均以 "cn-" 开头，唯独 cn-hongkong 属于非中国内地。
func isAliyunNonMainlandRegion(regionID string) bool {
	r := strings.ToLower(strings.TrimSpace(regionID))
	if r == "" {
		return false
	}
	if r == "cn-hongkong" || r == "cn-taipei" || r == "cn-macao" {
		return true
	}
	return !strings.HasPrefix(r, "cn-")
}

func fetchAliyunECS(ctx context.Context, ak, sk string, regions, instanceIDs []string) ([]AliyunECSInstance, error) {
	if len(regions) == 0 {
		regions = []string{defaultAliyunRegion}
	}
	var idsJSON string
	if len(instanceIDs) > 0 {
		b, _ := json.Marshal(instanceIDs)
		idsJSON = string(b)
	}

	var all []AliyunECSInstance
	var firstErr error
	for _, region := range regions {
		region = strings.TrimSpace(region)
		if region == "" {
			continue
		}
		extra := map[string]string{
			"RegionId": region,
			"PageSize": "100",
		}
		if idsJSON != "" {
			extra["InstanceIds"] = idsJSON
		}
		var resp struct {
			Instances struct {
				Instance []struct {
					InstanceId              string `json:"InstanceId"`
					InstanceName            string `json:"InstanceName"`
					RegionId                string `json:"RegionId"`
					ZoneId                  string `json:"ZoneId"`
					Status                  string `json:"Status"`
					InstanceType            string `json:"InstanceType"`
					Cpu                     int    `json:"Cpu"`
					Memory                  int    `json:"Memory"`
					OSName                  string `json:"OSName"`
					OSNameEn                string `json:"OSNameEn"`
					InstanceChargeType      string `json:"InstanceChargeType"`
					ExpiredTime             string `json:"ExpiredTime"`
					CreationTime            string `json:"CreationTime"`
					InternetMaxBandwidthOut int    `json:"InternetMaxBandwidthOut"`
					PublicIpAddress         struct {
						IpAddress []string `json:"IpAddress"`
					} `json:"PublicIpAddress"`
					EipAddress struct {
						IpAddress string `json:"IpAddress"`
					} `json:"EipAddress"`
				} `json:"Instance"`
			} `json:"Instances"`
		}
		endpoint := fmt.Sprintf("ecs.%s.aliyuncs.com", region)
		if err := aliyunCall(ctx, endpoint, "2014-05-26", "DescribeInstances", ak, sk, extra, &resp); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, it := range resp.Instances.Instance {
			ips := append([]string{}, it.PublicIpAddress.IpAddress...)
			if eip := strings.TrimSpace(it.EipAddress.IpAddress); eip != "" {
				dup := false
				for _, x := range ips {
					if x == eip {
						dup = true
						break
					}
				}
				if !dup {
					ips = append(ips, eip)
				}
			}
			osName := it.OSName
			if osName == "" {
				osName = it.OSNameEn
			}
			all = append(all, AliyunECSInstance{
				InstanceID:       it.InstanceId,
				InstanceName:     it.InstanceName,
				RegionID:         it.RegionId,
				ZoneID:           it.ZoneId,
				Status:           it.Status,
				InstanceType:     it.InstanceType,
				CPU:              it.Cpu,
				MemoryMB:         it.Memory,
				OSName:           osName,
				ChargeType:       it.InstanceChargeType,
				ExpiredTime:      it.ExpiredTime,
				CreationTime:     it.CreationTime,
				PublicIPs:        ips,
				BandwidthOutMbps: it.InternetMaxBandwidthOut,
			})
		}
	}
	if len(all) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return all, firstErr
}

func fetchAliyunBalance(ctx context.Context, ak, sk, billingEndpoint string) (*AliyunBalance, error) {
	if billingEndpoint == "" {
		billingEndpoint = defaultAliyunBillingEndpoint
	}
	var resp struct {
		Success bool   `json:"Success"`
		Code    string `json:"Code"`
		Message string `json:"Message"`
		Data    struct {
			AvailableAmount     string `json:"AvailableAmount"`
			AvailableCashAmount string `json:"AvailableCashAmount"`
			CreditAmount        string `json:"CreditAmount"`
			Currency            string `json:"Currency"`
		} `json:"Data"`
	}
	if err := aliyunCall(ctx, billingEndpoint, "2017-12-14", "QueryAccountBalance", ak, sk, nil, &resp); err != nil {
		return nil, err
	}
	if !resp.Success && resp.Message != "" {
		return nil, fmt.Errorf("QueryAccountBalance: %s", resp.Message)
	}
	return &AliyunBalance{
		AvailableAmount:     parseAliyunAmount(resp.Data.AvailableAmount),
		AvailableAmountRaw:  resp.Data.AvailableAmount,
		AvailableCashAmount: resp.Data.AvailableCashAmount,
		CreditAmount:        resp.Data.CreditAmount,
		Currency:            resp.Data.Currency,
	}, nil
}

func fetchAliyunBillOverview(ctx context.Context, ak, sk, billingEndpoint, billingCycle string) (*AliyunBillOverview, error) {
	if billingEndpoint == "" {
		billingEndpoint = defaultAliyunBillingEndpoint
	}
	var resp struct {
		Success bool   `json:"Success"`
		Code    string `json:"Code"`
		Message string `json:"Message"`
		Data    struct {
			BillingCycle string `json:"BillingCycle"`
			Items        struct {
				Item []struct {
					ProductCode       string  `json:"ProductCode"`
					ProductName       string  `json:"ProductName"`
					ProductDetail     string  `json:"ProductDetail"`
					Currency          string  `json:"Currency"`
					PretaxAmount      float64 `json:"PretaxAmount"`
					PaymentAmount     float64 `json:"PaymentAmount"`
					DeductedByCoupons float64 `json:"DeductedByCoupons"`
					OutstandingAmount float64 `json:"OutstandingAmount"`
				} `json:"Item"`
			} `json:"Items"`
		} `json:"Data"`
	}
	extra := map[string]string{"BillingCycle": billingCycle}
	if err := aliyunCall(ctx, billingEndpoint, "2017-12-14", "QueryBillOverview", ak, sk, extra, &resp); err != nil {
		return nil, err
	}
	if !resp.Success && resp.Message != "" {
		return nil, fmt.Errorf("QueryBillOverview: %s", resp.Message)
	}
	out := &AliyunBillOverview{
		BillingCycle: billingCycle,
		Items:        []AliyunBillItem{},
	}
	if resp.Data.BillingCycle != "" {
		out.BillingCycle = resp.Data.BillingCycle
	}
	for _, it := range resp.Data.Items.Item {
		if out.Currency == "" && it.Currency != "" {
			out.Currency = it.Currency
		}
		out.TotalPretax += it.PretaxAmount
		out.TotalPayment += it.PaymentAmount
		out.TotalCoupon += it.DeductedByCoupons
		out.TotalOutstanding += it.OutstandingAmount
		if it.PretaxAmount != 0 || it.PaymentAmount != 0 {
			out.Items = append(out.Items, AliyunBillItem{
				ProductCode:   it.ProductCode,
				ProductName:   it.ProductName,
				ProductDetail: it.ProductDetail,
				PretaxAmount:  it.PretaxAmount,
				PaymentAmount: it.PaymentAmount,
				Currency:      it.Currency,
			})
		}
	}
	sort.Slice(out.Items, func(i, j int) bool {
		return out.Items[i].PretaxAmount > out.Items[j].PretaxAmount
	})
	return out, nil
}

func fetchAliyunCDT(ctx context.Context, ak, sk string, freeGB float64, billingCycle string) (*AliyunCDTUsage, error) {
	if freeGB <= 0 {
		freeGB = defaultAliyunCDTFreeGB
	}
	var resp struct {
		TrafficDetails []struct {
			BusinessRegionId string `json:"BusinessRegionId"`
			ISPType          string `json:"ISPType"`
			Traffic          int64  `json:"Traffic"`
		} `json:"TrafficDetails"`
	}
	if err := aliyunCall(ctx, defaultAliyunCDTEndpoint, "2021-08-13", "ListCdtInternetTraffic", ak, sk, nil, &resp); err != nil {
		return nil, err
	}
	usage := &AliyunCDTUsage{
		BillingCycle: billingCycle,
		FreeGB:       freeGB,
		LimitBytes:   int64(math.Round(freeGB * 1024 * 1024 * 1024)),
		Details:      make([]AliyunCDTDetail, 0, len(resp.TrafficDetails)),
	}
	for _, d := range resp.TrafficDetails {
		nonML := isAliyunNonMainlandRegion(d.BusinessRegionId)
		usage.TotalBytes += d.Traffic
		if nonML {
			usage.NonMainlandBytes += d.Traffic
		} else {
			usage.MainlandBytes += d.Traffic
		}
		usage.Details = append(usage.Details, AliyunCDTDetail{
			BusinessRegionID: d.BusinessRegionId,
			ISPType:          d.ISPType,
			TrafficBytes:     d.Traffic,
			NonMainland:      nonML,
		})
	}
	sort.Slice(usage.Details, func(i, j int) bool {
		return usage.Details[i].TrafficBytes > usage.Details[j].TrafficBytes
	})
	if usage.LimitBytes > 0 {
		if usage.LimitBytes > usage.NonMainlandBytes {
			usage.RemainingBytes = usage.LimitBytes - usage.NonMainlandBytes
		}
		usage.UsedPercent = math.Min(100, float64(usage.NonMainlandBytes)*100/float64(usage.LimitBytes))
	}
	return usage, nil
}

// RefreshAliyun 立即从阿里云拉取最新快照，并写入内存与本地缓存文件。
func RefreshAliyun(ctx context.Context) (*AliyunSnapshot, error) {
	aliyunRefreshM.Lock()
	defer aliyunRefreshM.Unlock()

	c := getConf().Aliyun
	if !c.Enabled {
		return nil, errors.New("阿里云监控未启用")
	}
	if c.AccessKeyID == "" || c.AccessKeySecret == "" {
		return nil, errors.New("未配置阿里云 AccessKey ID 或 AccessKey Secret")
	}

	loc := singleton.Loc
	if loc == nil {
		loc = time.Local
	}
	cycle := time.Now().In(loc).Format("2006-01")

	snap := &AliyunSnapshot{
		UpdatedAt: time.Now(),
		Instances: []AliyunECSInstance{},
		Errors:    map[string]string{},
	}

	var wg sync.WaitGroup
	var mu sync.Mutex

	wg.Add(4)
	go func() {
		defer wg.Done()
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		insts, err := fetchAliyunECS(cctx, c.AccessKeyID, c.AccessKeySecret, c.Regions, c.InstanceIDs)
		mu.Lock()
		snap.Instances = insts
		if err != nil {
			snap.Errors["ecs"] = err.Error()
		}
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		bal, err := fetchAliyunBalance(cctx, c.AccessKeyID, c.AccessKeySecret, c.BillingEndpoint)
		mu.Lock()
		snap.Balance = bal
		if err != nil {
			snap.Errors["balance"] = err.Error()
		}
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		bill, err := fetchAliyunBillOverview(cctx, c.AccessKeyID, c.AccessKeySecret, c.BillingEndpoint, cycle)
		mu.Lock()
		snap.Bill = bill
		if err != nil {
			snap.Errors["bill"] = err.Error()
		}
		mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cdt, err := fetchAliyunCDT(cctx, c.AccessKeyID, c.AccessKeySecret, c.CDTFreeGB, cycle)
		mu.Lock()
		snap.CDT = cdt
		if err != nil {
			snap.Errors["cdt"] = err.Error()
		}
		mu.Unlock()
	}()
	wg.Wait()

	if len(snap.Errors) == 0 {
		snap.Errors = nil
	}

	aliyunMu.Lock()
	aliyunSnap = snap
	aliyunMu.Unlock()
	saveAliyunCache(snap)

	return enrichAliyunSnapshot(snap, c.Bindings), nil
}

func loadAliyunCache() {
	p := filepath.Join(dataDir, aliyunCacheFile)
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var snap AliyunSnapshot
	if json.Unmarshal(b, &snap) != nil || snap.UpdatedAt.IsZero() {
		return
	}
	aliyunMu.Lock()
	aliyunSnap = &snap
	aliyunMu.Unlock()
}

func saveAliyunCache(snap *AliyunSnapshot) {
	if snap == nil || dataDir == "" {
		return
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return
	}
	p := filepath.Join(dataDir, aliyunCacheFile)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, p)
}

func resolveServerForECS(inst AliyunECSInstance, bindings map[string]uint64, servers []*model.Server) (uint64, string, bool) {
	if sid, ok := bindings[inst.InstanceID]; ok && sid > 0 {
		for _, s := range servers {
			if s.ID == sid {
				return s.ID, s.Name, false
			}
		}
		return sid, fmt.Sprintf("#%d", sid), false
	}
	if len(inst.PublicIPs) == 0 {
		return 0, "", false
	}
	ipSet := make(map[string]struct{}, len(inst.PublicIPs))
	for _, ip := range inst.PublicIPs {
		if ip = strings.TrimSpace(ip); ip != "" {
			ipSet[ip] = struct{}{}
		}
	}
	for _, s := range servers {
		if s == nil || s.GeoIP == nil {
			continue
		}
		if _, ok := ipSet[strings.TrimSpace(s.GeoIP.IP.IPv4Addr)]; ok {
			return s.ID, s.Name, true
		}
		if _, ok := ipSet[strings.TrimSpace(s.GeoIP.IP.IPv6Addr)]; ok {
			return s.ID, s.Name, true
		}
	}
	return 0, "", false
}

func enrichAliyunSnapshot(src *AliyunSnapshot, bindings map[string]uint64) *AliyunSnapshot {
	if src == nil {
		return nil
	}
	cp := *src
	var servers []*model.Server
	if singleton.ServerShared != nil {
		servers = singleton.ServerShared.GetSortedList()
	}
	cp.Instances = make([]AliyunECSInstance, len(src.Instances))
	for i, inst := range src.Instances {
		sid, sname, auto := resolveServerForECS(inst, bindings, servers)
		inst.ServerID = sid
		inst.ServerName = sname
		inst.AutoMatched = auto
		cp.Instances[i] = inst
	}
	return &cp
}

// GetAliyunSnapshot 返回最近一次缓存的阿里云快照（动态附带探针服务器匹配状态）。
func GetAliyunSnapshot() *AliyunSnapshot {
	aliyunMu.RLock()
	snap := aliyunSnap
	aliyunMu.RUnlock()
	return enrichAliyunSnapshot(snap, getConf().Aliyun.Bindings)
}

// AliyunPublicTraffic 返回给前台卡片的 CDT 流量映射（key 为探针 server_id 字符串）。
// 仅在启用且允许前台展示时返回，且严格过滤对访客隐藏的服务器；不暴露余额/账单/实例 ID。
func AliyunPublicTraffic(signedIn bool) map[string]AliyunPublicTrafficEntry {
	c := getConf().Aliyun
	if !c.Enabled || !c.ExposeTraffic {
		return map[string]AliyunPublicTrafficEntry{}
	}
	snap := GetAliyunSnapshot()
	if snap == nil || snap.CDT == nil || snap.CDT.LimitBytes <= 0 {
		return map[string]AliyunPublicTrafficEntry{}
	}

	loc := singleton.Loc
	if loc == nil {
		loc = time.Local
	}
	now := time.Now().In(loc)
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	to := from.AddDate(0, 1, 0)

	out := map[string]AliyunPublicTrafficEntry{}
	for _, inst := range snap.Instances {
		if inst.ServerID == 0 {
			continue
		}
		if singleton.ServerShared != nil {
			s, ok := singleton.ServerShared.Get(inst.ServerID)
			if !ok || s == nil || (!signedIn && s.HideForGuest) {
				continue
			}
		}
		out[strconv.FormatUint(inst.ServerID, 10)] = AliyunPublicTrafficEntry{
			Used:  snap.CDT.NonMainlandBytes,
			Limit: snap.CDT.LimitBytes,
			From:  from,
			To:    to,
			Rule:  "阿里云 CDT",
		}
	}
	return out
}

// parseAliyunTime 解析阿里云常见的 ISO8601 时间（如 2026-12-31T16:00Z 或 RFC3339）。
func parseAliyunTime(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z", "2006-01-02T15:04:05Z"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("无法解析到期时间: %q", raw)
}

// SyncAliyunExpiry 把指定 ECS 实例的 ExpiredTime 写入对应探针服务器的 public_note.billingDataMod.endDate，
// 保留服务器原有账单与套餐字段不变。
func SyncAliyunExpiry(instanceID string, serverID uint64) (string, error) {
	snap := GetAliyunSnapshot()
	if snap == nil {
		return "", errors.New("暂无阿里云数据，请先刷新")
	}
	var inst *AliyunECSInstance
	for i := range snap.Instances {
		if snap.Instances[i].InstanceID == instanceID {
			inst = &snap.Instances[i]
			break
		}
	}
	if inst == nil {
		return "", fmt.Errorf("未找到 ECS 实例 %s", instanceID)
	}
	if serverID == 0 {
		serverID = inst.ServerID
	}
	if serverID == 0 {
		return "", errors.New("请先将该 ECS 实例关联到一台探针服务器")
	}
	expTime, err := parseAliyunTime(inst.ExpiredTime)
	if err != nil {
		return "", fmt.Errorf("该实例无有效到期时间（可能是按量付费）: %w", err)
	}

	var s model.Server
	if err := singleton.DB.First(&s, serverID).Error; err != nil {
		return "", fmt.Errorf("探针服务器 #%d 不存在", serverID)
	}

	noteObj := map[string]any{}
	trimmed := strings.TrimSpace(s.PublicNote)
	if strings.HasPrefix(trimmed, "{") {
		_ = json.Unmarshal([]byte(trimmed), &noteObj)
	}
	billMod, _ := noteObj["billingDataMod"].(map[string]any)
	if billMod == nil {
		billMod = map[string]any{}
	}
	loc := singleton.Loc
	if loc == nil {
		loc = time.Local
	}
	endISO := expTime.In(loc).Format(time.RFC3339)
	billMod["endDate"] = endISO
	noteObj["billingDataMod"] = billMod

	newRaw, err := json.Marshal(noteObj)
	if err != nil {
		return "", err
	}
	s.PublicNote = string(newRaw)
	if err := singleton.DB.Model(&model.Server{}).Where("id = ?", s.ID).Update("public_note", s.PublicNote).Error; err != nil {
		return "", err
	}
	if singleton.ServerShared != nil {
		singleton.ServerShared.Replace(&s)
	}
	return endISO, nil
}

// formatAliyunTelegramSummary 生成 Telegram `/aliyun` 命令回复文本。
func formatAliyunTelegramSummary() string {
	c := getConf().Aliyun
	if !c.Enabled || c.AccessKeyID == "" {
		return "尚未配置阿里云监控，请在后台「阿里云」页填写只读 AccessKey。"
	}
	snap := GetAliyunSnapshot()
	if snap == nil {
		var err error
		snap, err = RefreshAliyun(context.Background())
		if err != nil {
			return "❌ 拉取阿里云数据失败：" + esc(err.Error())
		}
	}

	loc := singleton.Loc
	if loc == nil {
		loc = time.Local
	}
	var sb strings.Builder
	sb.WriteString("☁️ <b>阿里云监控概览</b>\n")
	if snap.Balance != nil {
		cur := snap.Balance.Currency
		if cur == "" {
			cur = "USD"
		}
		sb.WriteString(fmt.Sprintf("💰 可用余额：<b>%s %s</b>\n", esc(snap.Balance.AvailableAmountRaw), esc(cur)))
	}
	if snap.Bill != nil {
		cur := snap.Bill.Currency
		if cur == "" && snap.Balance != nil {
			cur = snap.Balance.Currency
		}
		sb.WriteString(fmt.Sprintf("🧾 本月账单（%s）：<b>%.2f %s</b>\n", esc(snap.Bill.BillingCycle), snap.Bill.TotalPretax, esc(cur)))
	}
	if snap.CDT != nil {
		sb.WriteString(fmt.Sprintf("📶 CDT 免费流量：<b>%s / %.0f GB</b>（%.1f%%，剩余 %s）\n",
			fmtBytes(uint64(max(0, snap.CDT.NonMainlandBytes))),
			snap.CDT.FreeGB,
			snap.CDT.UsedPercent,
			fmtBytes(uint64(max(0, snap.CDT.RemainingBytes))),
		))
	}
	if len(snap.Instances) > 0 {
		sb.WriteString("\n<b>ECS 实例</b>\n")
		for _, inst := range snap.Instances {
			icon := "🟢"
			if !strings.EqualFold(inst.Status, "Running") {
				icon = "🔴"
			}
			name := inst.InstanceName
			if name == "" {
				name = inst.InstanceID
			}
			expStr := "按量/未知"
			if t, err := parseAliyunTime(inst.ExpiredTime); err == nil {
				days := int(math.Ceil(time.Until(t).Hours() / 24))
				expStr = fmt.Sprintf("%s（余 %d 天）", t.In(loc).Format("2006-01-02"), days)
			}
			sb.WriteString(fmt.Sprintf("%s <b>%s</b> · %s · %s\n", icon, esc(name), esc(inst.RegionID), esc(expStr)))
		}
	}
	sb.WriteString(fmt.Sprintf("\n<i>更新于 %s</i>", snap.UpdatedAt.In(loc).Format("01-02 15:04:05")))
	return sb.String()
}

// checkAliyunAndAlert 定时刷新阿里云快照并在触发阈值时通过 Telegram 告警。
func checkAliyunAndAlert(b *bot, st *notifyState, lastRefresh *time.Time, now time.Time) {
	c := getConf().Aliyun
	if !c.Enabled || c.AccessKeyID == "" || c.AccessKeySecret == "" {
		return
	}
	interval := time.Duration(c.IntervalMinutes) * time.Minute
	if interval < 5*time.Minute {
		interval = defaultAliyunIntervalMin * time.Minute
	}
	if !lastRefresh.IsZero() && now.Sub(*lastRefresh) < interval {
		return
	}
	*lastRefresh = now

	snap, err := RefreshAliyun(context.Background())
	if err != nil {
		log.Printf("PROBE>> 阿里云定时刷新失败: %v", err)
		return
	}
	if b == nil || snap == nil {
		return
	}

	loc := singleton.Loc
	if loc == nil {
		loc = time.Local
	}
	local := now.In(loc)
	month := local.Format("2006-01")
	today := local.Format("2006-01-02")

	// CDT 流量阈值告警（按月去重）
	if snap.CDT != nil && snap.CDT.LimitBytes > 0 {
		hit := 0
		for _, th := range c.CDTAlertPercents {
			if snap.CDT.UsedPercent >= float64(th) && th > hit {
				hit = th
			}
		}
		if hit > 0 && st.mark(fmt.Sprintf("aliyun:cdt:%s:%d", month, hit)) {
			b.broadcast(fmt.Sprintf(
				"☁️ <b>阿里云 CDT 流量提醒</b>\n本月非中国内地公网出站已用 <b>%.1f%%</b>（%s / %.0f GB），剩余 %s。",
				snap.CDT.UsedPercent,
				fmtBytes(uint64(max(0, snap.CDT.NonMainlandBytes))),
				snap.CDT.FreeGB,
				fmtBytes(uint64(max(0, snap.CDT.RemainingBytes))),
			))
		}
	}

	// 账户余额低于阈值告警（按天去重）
	if snap.Balance != nil && c.BalanceAlertBelow > 0 && snap.Balance.AvailableAmount < c.BalanceAlertBelow {
		if st.mark(fmt.Sprintf("aliyun:balance:%s", today)) {
			cur := snap.Balance.Currency
			if cur == "" {
				cur = "USD"
			}
			b.broadcast(fmt.Sprintf(
				"💳 <b>阿里云余额不足提醒</b>\n当前可用余额 <b>%s %s</b>，已低于告警阈值 %.2f。",
				esc(snap.Balance.AvailableAmountRaw),
				esc(cur),
				c.BalanceAlertBelow,
			))
		}
	}
}
