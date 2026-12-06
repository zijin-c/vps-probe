// Package probe 是只读分支新增的功能：Telegram 交互机器人、到期/流量/离线提醒、
// 以及一键备份与恢复。配置独立存放在 data/probe.yaml，避免与面板自身
// 的 config.yaml 保存逻辑互相覆盖。
package probe

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

type TelegramConf struct {
	BotToken        string  `yaml:"bot_token"`
	ChatIDs         []int64 `yaml:"chat_ids"`
	APIBase         string  `yaml:"api_base"`
	NotifyOffline   bool    `yaml:"notify_offline"`
	OfflineSeconds  int     `yaml:"offline_seconds"`
	TrafficPercents []int   `yaml:"traffic_percents"`
	ExpireDays      []int   `yaml:"expire_days"`
	NotifyHour      int     `yaml:"notify_hour"`
}

type BackupConf struct {
	Daily          bool `yaml:"daily"`
	Hour           int  `yaml:"hour"`
	Keep           int  `yaml:"keep"`
	SendToTelegram bool `yaml:"send_to_telegram"`
	IncludeHistory bool `yaml:"include_history"`
}

// QualityConf 控制 Agent 内置的 IP / 线路质量检测。密钥都是可选的，
// 会随检测计划下发给 Agent，用于查询需要授权的 IP 数据库。
type QualityConf struct {
	IntervalHours  int    `yaml:"interval_hours"`
	IPInfoToken    string `yaml:"ipinfo_token"`
	AbuseIPDBKey   string `yaml:"abuseipdb_key"`
	IP2LocationKey string `yaml:"ip2location_key"`
}

type SiteConf struct {
	FooterText string `yaml:"footer_text"`
	Theme      string `yaml:"theme"`      // 前台主题 id（见 web/src/themes）
	ThemeMode  string `yaml:"theme_mode"` // 访客默认明暗：auto / dark / light
}

// HistoryConf 控制面板的历史数据（TSDB）。默认开启并存放在 data/tsdb，
// 不需要再手动改 config.yaml；在后台切换后面板会自动重启生效。
type HistoryConf struct {
	Enabled       bool `yaml:"enabled"`
	RetentionDays int  `yaml:"retention_days"`
}

type Config struct {
	Site     SiteConf     `yaml:"site"`
	Telegram TelegramConf `yaml:"telegram"`
	Backup   BackupConf   `yaml:"backup"`
	Quality  QualityConf  `yaml:"quality"`
	History  HistoryConf  `yaml:"history"`
	Aliyun   AliyunConf   `yaml:"aliyun"`
}

const (
	defaultTheme     = "observatory"
	defaultThemeMode = "auto"
)

func normTheme(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" || len(s) > 40 {
		return defaultTheme
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return defaultTheme
		}
	}
	return s
}

func normMode(s string) string {
	switch s {
	case "dark", "light", "auto":
		return s
	}
	return defaultThemeMode
}

// HistorySettings 返回历史数据开关与保留天数，供 main 在初始化 TSDB 前使用。
func HistorySettings() (enabled bool, path string, retentionDays int) {
	c := getConf()
	return c.History.Enabled, filepath.Join(dataDir, "tsdb"), c.History.RetentionDays
}

const defaultFooterText = "VPS 探针 · 状态监控"

func defaultConfig() Config {
	return Config{
		Site: SiteConf{
			FooterText: defaultFooterText,
			Theme:      defaultTheme,
			ThemeMode:  defaultThemeMode,
		},
		History: HistoryConf{Enabled: true, RetentionDays: 30},
		Telegram: TelegramConf{
			APIBase:         "https://api.telegram.org",
			NotifyOffline:   true,
			OfflineSeconds:  120,
			TrafficPercents: []int{80, 90, 100},
			ExpireDays:      []int{7, 3, 1},
			NotifyHour:      10,
		},
		Backup: BackupConf{
			Daily:          false,
			Hour:           4,
			Keep:           7,
			SendToTelegram: false,
			IncludeHistory: false,
		},
		Quality: QualityConf{IntervalHours: 24},
		Aliyun: AliyunConf{
			Regions:          []string{defaultAliyunRegion},
			BillingEndpoint:  defaultAliyunBillingEndpoint,
			CDTFreeGB:        defaultAliyunCDTFreeGB,
			IntervalMinutes:  defaultAliyunIntervalMin,
			CDTAlertPercents: []int{80, 90, 95},
			ExposeTraffic:    true,
			Bindings:         map[string]uint64{},
		},
	}
}

const configTemplate = `# 只读探针扩展配置（Telegram 机器人 + 备份）
# 修改后重启面板生效。也可用环境变量覆盖：PROBE_TG_TOKEN、PROBE_TG_CHAT_IDS（逗号分隔）
telegram:
  bot_token: ""            # 从 @BotFather 获取
  chat_ids: []             # 允许使用机器人/接收通知的 chat id，给机器人发 /id 可查看
  api_base: "https://api.telegram.org"  # 国内机器可换成自建反代地址
  notify_offline: true     # 离线/恢复通知
  offline_seconds: 120     # 超过多少秒无上报视为离线
  traffic_percents: [80, 90, 100]  # 周期流量达到这些百分比时提醒（需在面板配置周期流量告警规则）
  expire_days: [7, 3, 1]   # 到期前这些天提醒（读取服务器"公开备注"里的账单信息）
  notify_hour: 10          # 每天几点检查到期

backup:
  daily: false             # 每天自动备份到 data/backups/（默认关闭，推荐在后台手动点击下载）
  hour: 4                  # 几点执行
  keep: 7                  # 保留份数
  send_to_telegram: false  # 同时把备份文件发给 Telegram（文件里含密钥，注意私聊）
  include_history: false   # 是否包含 TSDB 监控历史（体积较大）

quality:                   # Agent 内置的 IP 质量 / 流媒体解锁 / 三网回程检测
  interval_hours: 24       # 自动重测间隔
  ipinfo_token: ""         # 可选：ipinfo.io token，额外提供使用类型与隐私标记
  abuseipdb_key: ""        # 可选：AbuseIPDB 免费密钥，提供滥用评分
  ip2location_key: ""      # 可选：IP2Location.io 密钥，提供欺诈评分
`

var (
	confMu   sync.RWMutex
	conf     = defaultConfig()
	dataDir  = "data"
	confPath = filepath.Join("data", "probe.yaml")
)

// Init 加载 probe.yaml；文件不存在时写入带注释的模板。
func Init(dir string) error {
	dataDir = dir
	confPath = filepath.Join(dir, "probe.yaml")
	c := defaultConfig()
	b, err := os.ReadFile(confPath)
	switch {
	case os.IsNotExist(err):
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(confPath, []byte(configTemplate), 0o600); err != nil {
			return err
		}
		log.Printf("PROBE>> 已生成配置模板 %s", confPath)
	case err != nil:
		return err
	default:
		if err := yaml.Unmarshal(b, &c); err != nil {
			return fmt.Errorf("解析 %s 失败: %w", confPath, err)
		}
	}
	if v := strings.TrimSpace(os.Getenv("PROBE_TG_TOKEN")); v != "" {
		c.Telegram.BotToken = v
	}
	if v := strings.TrimSpace(os.Getenv("PROBE_TG_CHAT_IDS")); v != "" {
		c.Telegram.ChatIDs = nil
		for _, p := range strings.Split(v, ",") {
			if id, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64); err == nil {
				c.Telegram.ChatIDs = append(c.Telegram.ChatIDs, id)
			}
		}
	}
	if c.Telegram.APIBase == "" {
		c.Telegram.APIBase = "https://api.telegram.org"
	}
	c.Telegram.APIBase = strings.TrimRight(c.Telegram.APIBase, "/")
	if c.Telegram.OfflineSeconds < 30 {
		c.Telegram.OfflineSeconds = 30
	}
	if c.Backup.Keep <= 0 {
		c.Backup.Keep = 7
	}
	c.Site.Theme = normTheme(c.Site.Theme)
	c.Site.ThemeMode = normMode(c.Site.ThemeMode)
	if c.History.RetentionDays <= 0 {
		c.History.RetentionDays = 30
	}
	if v := strings.TrimSpace(os.Getenv("PROBE_ALIYUN_AK")); v != "" {
		c.Aliyun.AccessKeyID = v
	}
	if v := strings.TrimSpace(os.Getenv("PROBE_ALIYUN_SK")); v != "" {
		c.Aliyun.AccessKeySecret = v
	}
	if len(c.Aliyun.Regions) == 0 {
		c.Aliyun.Regions = []string{defaultAliyunRegion}
	}
	if strings.TrimSpace(c.Aliyun.BillingEndpoint) == "" {
		c.Aliyun.BillingEndpoint = defaultAliyunBillingEndpoint
	}
	if c.Aliyun.CDTFreeGB <= 0 {
		c.Aliyun.CDTFreeGB = defaultAliyunCDTFreeGB
	}
	if c.Aliyun.IntervalMinutes < 5 {
		c.Aliyun.IntervalMinutes = defaultAliyunIntervalMin
	}
	if c.Aliyun.Bindings == nil {
		c.Aliyun.Bindings = map[string]uint64{}
	}
	confMu.Lock()
	conf = c
	confMu.Unlock()
	loadAliyunCache()
	return nil
}

func getConf() Config {
	confMu.RLock()
	defer confMu.RUnlock()
	return conf
}

// ConfigView 是返回给管理后台的配置视图，敏感密钥不回显明文。
type ConfigView struct {
	Site struct {
		FooterText string `json:"footer_text"`
		Theme      string `json:"theme"`
		ThemeMode  string `json:"theme_mode"`
	} `json:"site"`
	History struct {
		Enabled       bool `json:"enabled"`
		RetentionDays int  `json:"retention_days"`
		Active        bool `json:"active"` // 当前进程是否真的在记录（改动后需重启才会变化）
	} `json:"history"`
	Telegram struct {
		HasBotToken     bool    `json:"has_bot_token"`
		ChatIDs         []int64 `json:"chat_ids"`
		APIBase         string  `json:"api_base"`
		NotifyOffline   bool    `json:"notify_offline"`
		OfflineSeconds  int     `json:"offline_seconds"`
		TrafficPercents []int   `json:"traffic_percents"`
		ExpireDays      []int   `json:"expire_days"`
		NotifyHour      int     `json:"notify_hour"`
		Running         bool    `json:"running"`
	} `json:"telegram"`
	Backup struct {
		Daily          bool `json:"daily"`
		Hour           int  `json:"hour"`
		Keep           int  `json:"keep"`
		SendToTelegram bool `json:"send_to_telegram"`
		IncludeHistory bool `json:"include_history"`
	} `json:"backup"`
	Quality struct {
		IntervalHours     int  `json:"interval_hours"`
		HasIPInfoToken    bool `json:"has_ipinfo_token"`
		HasAbuseIPDBKey   bool `json:"has_abuseipdb_key"`
		HasIP2LocationKey bool `json:"has_ip2location_key"`
	} `json:"quality"`
	Aliyun struct {
		Enabled            bool              `json:"enabled"`
		HasAccessKeyID     bool              `json:"has_access_key_id"`
		AccessKeyIDMasked  string            `json:"access_key_id_masked"`
		HasAccessKeySecret bool              `json:"has_access_key_secret"`
		Regions            []string          `json:"regions"`
		InstanceIDs        []string          `json:"instance_ids"`
		BillingEndpoint    string            `json:"billing_endpoint"`
		CDTFreeGB          float64           `json:"cdt_free_gb"`
		IntervalMinutes    int               `json:"interval_minutes"`
		CDTAlertPercents   []int             `json:"cdt_alert_percents"`
		BalanceAlertBelow  float64           `json:"balance_alert_below"`
		ExposeTraffic      bool              `json:"expose_traffic"`
		Bindings           map[string]uint64 `json:"bindings"`
	} `json:"aliyun"`
}

// ConfigPatch 是后台提交的配置更新。密钥字段留空表示保持原值，传 "-" 表示清空。
type ConfigPatch struct {
	Site *struct {
		FooterText *string `json:"footer_text"`
		Theme      *string `json:"theme"`
		ThemeMode  *string `json:"theme_mode"`
	} `json:"site"`
	History *struct {
		Enabled       *bool `json:"enabled"`
		RetentionDays *int  `json:"retention_days"`
	} `json:"history"`
	Telegram *struct {
		BotToken        *string  `json:"bot_token"`
		ChatIDs         *[]int64 `json:"chat_ids"`
		APIBase         *string  `json:"api_base"`
		NotifyOffline   *bool    `json:"notify_offline"`
		OfflineSeconds  *int     `json:"offline_seconds"`
		TrafficPercents *[]int   `json:"traffic_percents"`
		ExpireDays      *[]int   `json:"expire_days"`
		NotifyHour      *int     `json:"notify_hour"`
	} `json:"telegram"`
	Backup *struct {
		Daily          *bool `json:"daily"`
		Hour           *int  `json:"hour"`
		Keep           *int  `json:"keep"`
		SendToTelegram *bool `json:"send_to_telegram"`
		IncludeHistory *bool `json:"include_history"`
	} `json:"backup"`
	Quality *struct {
		IntervalHours  *int    `json:"interval_hours"`
		IPInfoToken    *string `json:"ipinfo_token"`
		AbuseIPDBKey   *string `json:"abuseipdb_key"`
		IP2LocationKey *string `json:"ip2location_key"`
	} `json:"quality"`
	Aliyun *struct {
		Enabled           *bool              `json:"enabled"`
		AccessKeyID       *string            `json:"access_key_id"`
		AccessKeySecret   *string            `json:"access_key_secret"`
		Regions           *[]string          `json:"regions"`
		InstanceIDs       *[]string          `json:"instance_ids"`
		BillingEndpoint   *string            `json:"billing_endpoint"`
		CDTFreeGB         *float64           `json:"cdt_free_gb"`
		IntervalMinutes   *int               `json:"interval_minutes"`
		CDTAlertPercents  *[]int             `json:"cdt_alert_percents"`
		BalanceAlertBelow *float64           `json:"balance_alert_below"`
		ExposeTraffic     *bool              `json:"expose_traffic"`
		Bindings          *map[string]uint64 `json:"bindings"`
	} `json:"aliyun"`
}

func GetConfigView() ConfigView {
	c := getConf()
	var v ConfigView
	v.Site.FooterText = c.Site.FooterText
	v.Site.Theme = c.Site.Theme
	v.Site.ThemeMode = c.Site.ThemeMode
	v.History.Enabled = c.History.Enabled
	v.History.RetentionDays = c.History.RetentionDays
	v.History.Active = historyActive
	v.Telegram.HasBotToken = c.Telegram.BotToken != ""
	v.Telegram.ChatIDs = append([]int64{}, c.Telegram.ChatIDs...)
	if v.Telegram.ChatIDs == nil {
		v.Telegram.ChatIDs = []int64{}
	}
	v.Telegram.APIBase = c.Telegram.APIBase
	v.Telegram.NotifyOffline = c.Telegram.NotifyOffline
	v.Telegram.OfflineSeconds = c.Telegram.OfflineSeconds
	v.Telegram.TrafficPercents = append([]int{}, c.Telegram.TrafficPercents...)
	if v.Telegram.TrafficPercents == nil {
		v.Telegram.TrafficPercents = []int{}
	}
	v.Telegram.ExpireDays = append([]int{}, c.Telegram.ExpireDays...)
	if v.Telegram.ExpireDays == nil {
		v.Telegram.ExpireDays = []int{}
	}
	v.Telegram.NotifyHour = c.Telegram.NotifyHour
	v.Telegram.Running = isBotRunning()

	v.Backup.Daily = c.Backup.Daily
	v.Backup.Hour = c.Backup.Hour
	v.Backup.Keep = c.Backup.Keep
	v.Backup.SendToTelegram = c.Backup.SendToTelegram
	v.Backup.IncludeHistory = c.Backup.IncludeHistory

	v.Quality.IntervalHours = c.Quality.IntervalHours
	v.Quality.HasIPInfoToken = c.Quality.IPInfoToken != ""
	v.Quality.HasAbuseIPDBKey = c.Quality.AbuseIPDBKey != ""
	v.Quality.HasIP2LocationKey = c.Quality.IP2LocationKey != ""

	v.Aliyun.Enabled = c.Aliyun.Enabled
	v.Aliyun.HasAccessKeyID = c.Aliyun.AccessKeyID != ""
	v.Aliyun.AccessKeyIDMasked = maskAccessKeyID(c.Aliyun.AccessKeyID)
	v.Aliyun.HasAccessKeySecret = c.Aliyun.AccessKeySecret != ""
	v.Aliyun.Regions = append([]string{}, c.Aliyun.Regions...)
	if v.Aliyun.Regions == nil {
		v.Aliyun.Regions = []string{defaultAliyunRegion}
	}
	v.Aliyun.InstanceIDs = append([]string{}, c.Aliyun.InstanceIDs...)
	if v.Aliyun.InstanceIDs == nil {
		v.Aliyun.InstanceIDs = []string{}
	}
	v.Aliyun.BillingEndpoint = c.Aliyun.BillingEndpoint
	if v.Aliyun.BillingEndpoint == "" {
		v.Aliyun.BillingEndpoint = defaultAliyunBillingEndpoint
	}
	v.Aliyun.CDTFreeGB = c.Aliyun.CDTFreeGB
	if v.Aliyun.CDTFreeGB <= 0 {
		v.Aliyun.CDTFreeGB = defaultAliyunCDTFreeGB
	}
	v.Aliyun.IntervalMinutes = c.Aliyun.IntervalMinutes
	if v.Aliyun.IntervalMinutes < 5 {
		v.Aliyun.IntervalMinutes = defaultAliyunIntervalMin
	}
	v.Aliyun.CDTAlertPercents = append([]int{}, c.Aliyun.CDTAlertPercents...)
	if v.Aliyun.CDTAlertPercents == nil {
		v.Aliyun.CDTAlertPercents = []int{}
	}
	v.Aliyun.BalanceAlertBelow = c.Aliyun.BalanceAlertBelow
	v.Aliyun.ExposeTraffic = c.Aliyun.ExposeTraffic
	v.Aliyun.Bindings = map[string]uint64{}
	for k, sid := range c.Aliyun.Bindings {
		if sid > 0 {
			v.Aliyun.Bindings[k] = sid
		}
	}
	return v
}

func applySecretPatch(dst *string, src *string) bool {
	if src == nil {
		return false
	}
	v := strings.TrimSpace(*src)
	if v == "" {
		return false
	}
	if v == "-" {
		changed := *dst != ""
		*dst = ""
		return changed
	}
	changed := *dst != v
	*dst = v
	return changed
}

// SaveConfigPatch 更新内存与 data/probe.yaml，返回是否需要重启才能生效（例如修改了 TG token / chat_ids / api_base）。
func SaveConfigPatch(p ConfigPatch) (needRestart bool, err error) {
	confMu.Lock()
	c := conf
	if p.Site != nil {
		if p.Site.FooterText != nil {
			c.Site.FooterText = strings.TrimSpace(*p.Site.FooterText)
		}
		if p.Site.Theme != nil {
			c.Site.Theme = normTheme(*p.Site.Theme)
		}
		if p.Site.ThemeMode != nil {
			c.Site.ThemeMode = normMode(*p.Site.ThemeMode)
		}
	}
	if p.History != nil {
		if p.History.Enabled != nil && *p.History.Enabled != c.History.Enabled {
			c.History.Enabled = *p.History.Enabled
			needRestart = true
		}
		if p.History.RetentionDays != nil {
			d := *p.History.RetentionDays
			if d < 1 {
				d = 1
			} else if d > 365 {
				d = 365
			}
			if d != c.History.RetentionDays {
				c.History.RetentionDays = d
				needRestart = true
			}
		}
	}
	if p.Telegram != nil {
		t := p.Telegram
		if applySecretPatch(&c.Telegram.BotToken, t.BotToken) {
			needRestart = true
		}
		if t.ChatIDs != nil {
			c.Telegram.ChatIDs = append([]int64{}, (*t.ChatIDs)...)
			needRestart = true
		}
		if t.APIBase != nil {
			base := strings.TrimRight(strings.TrimSpace(*t.APIBase), "/")
			if base == "" {
				base = "https://api.telegram.org"
			}
			if base != c.Telegram.APIBase {
				c.Telegram.APIBase = base
				needRestart = true
			}
		}
		if t.NotifyOffline != nil {
			c.Telegram.NotifyOffline = *t.NotifyOffline
		}
		if t.OfflineSeconds != nil {
			s := *t.OfflineSeconds
			if s < 30 {
				s = 30
			}
			c.Telegram.OfflineSeconds = s
		}
		if t.TrafficPercents != nil {
			c.Telegram.TrafficPercents = append([]int{}, (*t.TrafficPercents)...)
		}
		if t.ExpireDays != nil {
			c.Telegram.ExpireDays = append([]int{}, (*t.ExpireDays)...)
		}
		if t.NotifyHour != nil {
			h := *t.NotifyHour
			if h < 0 {
				h = 0
			} else if h > 23 {
				h = 23
			}
			c.Telegram.NotifyHour = h
		}
	}
	if p.Backup != nil {
		b := p.Backup
		if b.Daily != nil {
			c.Backup.Daily = *b.Daily
		}
		if b.Hour != nil {
			h := *b.Hour
			if h < 0 {
				h = 0
			} else if h > 23 {
				h = 23
			}
			c.Backup.Hour = h
		}
		if b.Keep != nil {
			k := *b.Keep
			if k < 1 {
				k = 1
			} else if k > 90 {
				k = 90
			}
			c.Backup.Keep = k
		}
		if b.SendToTelegram != nil {
			c.Backup.SendToTelegram = *b.SendToTelegram
		}
		if b.IncludeHistory != nil {
			c.Backup.IncludeHistory = *b.IncludeHistory
		}
	}
	if p.Quality != nil {
		q := p.Quality
		if q.IntervalHours != nil {
			ih := *q.IntervalHours
			if ih < 1 {
				ih = 1
			} else if ih > 720 {
				ih = 720
			}
			c.Quality.IntervalHours = ih
		}
		applySecretPatch(&c.Quality.IPInfoToken, q.IPInfoToken)
		applySecretPatch(&c.Quality.AbuseIPDBKey, q.AbuseIPDBKey)
		applySecretPatch(&c.Quality.IP2LocationKey, q.IP2LocationKey)
	}
	if p.Aliyun != nil {
		a := p.Aliyun
		if a.Enabled != nil {
			c.Aliyun.Enabled = *a.Enabled
		}
		applySecretPatch(&c.Aliyun.AccessKeyID, a.AccessKeyID)
		applySecretPatch(&c.Aliyun.AccessKeySecret, a.AccessKeySecret)
		if a.Regions != nil {
			var rs []string
			for _, r := range *a.Regions {
				if r = strings.TrimSpace(r); r != "" {
					rs = append(rs, r)
				}
			}
			if len(rs) == 0 {
				rs = []string{defaultAliyunRegion}
			}
			c.Aliyun.Regions = rs
		}
		if a.InstanceIDs != nil {
			var ids []string
			for _, id := range *a.InstanceIDs {
				if id = strings.TrimSpace(id); id != "" {
					ids = append(ids, id)
				}
			}
			c.Aliyun.InstanceIDs = ids
		}
		if a.BillingEndpoint != nil {
			ep := strings.TrimSpace(*a.BillingEndpoint)
			ep = strings.TrimPrefix(ep, "https://")
			ep = strings.TrimPrefix(ep, "http://")
			ep = strings.TrimRight(ep, "/")
			if ep == "" {
				ep = defaultAliyunBillingEndpoint
			}
			c.Aliyun.BillingEndpoint = ep
		}
		if a.CDTFreeGB != nil {
			gb := *a.CDTFreeGB
			if gb <= 0 {
				gb = defaultAliyunCDTFreeGB
			}
			c.Aliyun.CDTFreeGB = gb
		}
		if a.IntervalMinutes != nil {
			iv := *a.IntervalMinutes
			if iv < 5 {
				iv = 5
			} else if iv > 1440 {
				iv = 1440
			}
			c.Aliyun.IntervalMinutes = iv
		}
		if a.CDTAlertPercents != nil {
			c.Aliyun.CDTAlertPercents = append([]int{}, (*a.CDTAlertPercents)...)
		}
		if a.BalanceAlertBelow != nil {
			v := *a.BalanceAlertBelow
			if v < 0 {
				v = 0
			}
			c.Aliyun.BalanceAlertBelow = v
		}
		if a.ExposeTraffic != nil {
			c.Aliyun.ExposeTraffic = *a.ExposeTraffic
		}
		if a.Bindings != nil {
			bm := map[string]uint64{}
			for k, sid := range *a.Bindings {
				if k = strings.TrimSpace(k); k != "" && sid > 0 {
					bm[k] = sid
				}
			}
			c.Aliyun.Bindings = bm
		}
	}

	raw, err := yaml.Marshal(&c)
	if err != nil {
		confMu.Unlock()
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(confPath), 0o750); err != nil {
		confMu.Unlock()
		return false, err
	}
	tmp := confPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		confMu.Unlock()
		return false, err
	}
	if err := os.Rename(tmp, confPath); err != nil {
		_ = os.Remove(tmp)
		confMu.Unlock()
		return false, err
	}
	conf = c
	confMu.Unlock()
	return needRestart, nil
}

// DataDir 返回数据目录。
func DataDir() string { return dataDir }

// historyActive 记录本进程启动时 TSDB 是否真的开启（由 main 设置）。
var historyActive bool

func SetHistoryActive(v bool) { historyActive = v }

// SiteMeta 是前台公开读取的站点外观信息。
func SiteMeta() map[string]string {
	c := getConf()
	return map[string]string{
		"footer_text": c.Site.FooterText,
		"theme":       c.Site.Theme,
		"theme_mode":  c.Site.ThemeMode,
	}
}
