package controller

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/goccy/go-json"

	"github.com/nezhahq/nezha/model"
	"github.com/nezhahq/nezha/service/probe"
	"github.com/nezhahq/nezha/service/rpc"
	"github.com/nezhahq/nezha/service/singleton"
)

// 执行命令 / 开放接口。
//
// 安全边界（两侧都要放行才会执行）：
//   - 面板：管理员登录（JWT + CSRF），或管理员签发的 API Token（Bearer，需 nezha:server:exec，
//     受 Token 的服务器白名单约束）；每次执行都写日志；
//   - Agent：必须在被控机本地 config.yml 设置 enable_command: true，否则直接回拒绝。
//
// 命令由 sh -c（Windows 为 cmd /c）执行，不开 pty，结束或超时后整个进程组被回收；
// 需要后台常驻请自行 setsid / systemd-run 脱离会话。
const (
	probeExecMaxCmdBytes      = 64 * 1024
	probeExecDefaultTimeout   = 30
	probeExecMaxTimeout       = 3600
	probeExecDefaultOutput    = 64 * 1024
	probeExecMaxOutput        = 1024 * 1024
	probeExecAuditPreviewSize = 300
	probeExecBatchParallel    = 16
)

type probeExecBody struct {
	Command        string `json:"command"`
	TimeoutSeconds uint32 `json:"timeout_seconds"`
	MaxOutputBytes uint32 `json:"max_output_bytes"`
}

type probeBatchBody struct {
	probeExecBody
	ServerIDs []uint64 `json:"server_ids"`
	All       bool     `json:"all"`
}

type probeBatchItem struct {
	ServerID uint64            `json:"server_id"`
	Name     string            `json:"name"`
	OK       bool              `json:"ok"`
	Error    string            `json:"error,omitempty"`
	Result   *model.ExecResult `json:"result,omitempty"`
}

// registerProbeOpenRoutes 注册开放接口：同一组路由既接受管理员登录态，也接受 API Token。
func registerProbeOpenRoutes(r *gin.Engine, authMw gin.HandlerFunc) {
	g := r.Group("api/v1/probe/open", authMw, csrfMiddleware(), probeAdminOnly)
	g.GET("/servers", restScopeMiddleware(model.ScopeServerRead), probeOpenServers)
	g.POST("/exec", restScopeMiddleware(model.ScopeServerExec), probeExecBatch)
	g.POST("/exec/:id", restScopeMiddleware(model.ScopeServerExec), probeExecCommand)
}

func (b *probeExecBody) normalize() (string, error) {
	command := strings.TrimSpace(b.Command)
	if command == "" {
		return "", errors.New("命令不能为空")
	}
	if len(command) > probeExecMaxCmdBytes || !utf8.ValidString(command) {
		return "", errors.New("命令过长或包含非法字符")
	}
	if b.TimeoutSeconds == 0 {
		b.TimeoutSeconds = probeExecDefaultTimeout
	}
	if b.TimeoutSeconds > probeExecMaxTimeout {
		b.TimeoutSeconds = probeExecMaxTimeout
	}
	if b.MaxOutputBytes == 0 {
		b.MaxOutputBytes = probeExecDefaultOutput
	}
	if b.MaxOutputBytes > probeExecMaxOutput {
		b.MaxOutputBytes = probeExecMaxOutput
	}
	return command, nil
}

func probeCanAccess(c *gin.Context, id uint64) bool {
	tok := APITokenFromContext(c)
	return tok == nil || tok.CanAccessServer(id)
}

func probeCaller(c *gin.Context) string {
	name := "?"
	if u, ok := c.Get(model.CtxKeyAuthorizedUser); ok {
		if user, ok := u.(*model.User); ok && user != nil {
			name = user.Username
		}
	}
	if tok := APITokenFromContext(c); tok != nil {
		name += "/token:" + tok.Name
	}
	return name
}

// runProbeExec 向一台服务器下发命令并等结果。ctx 需已带上控制权身份。
func runProbeExec(ctx context.Context, caller, ip string, s *model.Server, command string, body probeExecBody) (*model.ExecResult, error) {
	shell, flag := "sh", "-c"
	// Windows Agent 上报的 Platform 形如 "Microsoft Windows 11 Pro"，Linux 为发行版名（debian / ubuntu …）
	if rt := s.RuntimeSnapshot(); rt.Host != nil && strings.Contains(strings.ToLower(rt.Host.Platform), "windows") {
		shell, flag = "cmd", "/c"
	}
	preview := command
	if len(preview) > probeExecAuditPreviewSize {
		preview = preview[:probeExecAuditPreviewSize] + "…"
	}
	log.Printf("NEZHA>> probe exec: user=%s ip=%s server=%d(%s) timeout=%ds cmd=%q", caller, ip, s.ID, s.Name, body.TimeoutSeconds, preview)

	raw, err := rpc.CallAgentCommand(ctx, s.ID, model.ExecRequest{
		Cmd:            shell,
		Args:           []string{flag, command},
		TimeoutSeconds: body.TimeoutSeconds,
		MaxOutputBytes: body.MaxOutputBytes,
	}, callAgentTimeout(body.TimeoutSeconds, probeExecDefaultTimeout))
	if err != nil {
		switch {
		case errors.Is(err, rpc.ErrAgentOffline):
			return nil, errors.New("服务器离线")
		case errors.Is(err, rpc.ErrAgentTimeout):
			return nil, errors.New("等待 Agent 回包超时（旧版只读 Agent 不会回应命令任务，请升级 Agent）")
		}
		return nil, err
	}
	var res model.ExecResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func probeExecCommand(c *gin.Context) {
	id, s, ok := probeServerParam(c)
	if !ok {
		return
	}
	if !probeCanAccess(c, id) {
		c.JSON(http.StatusForbidden, newErrorResponse(errors.New("api token 无权访问这台服务器")))
		return
	}
	var body probeExecBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusOK, newErrorResponse(errors.New("invalid request")))
		return
	}
	command, err := body.normalize()
	if err != nil {
		c.JSON(http.StatusOK, newErrorResponse(err))
		return
	}
	ctx := singleton.WithServerControlIdentity(c.Request.Context(), getUid(c), true)
	res, err := runProbeExec(ctx, probeCaller(c), c.ClientIP(), s, command, body)
	if err != nil {
		c.JSON(http.StatusOK, newErrorResponse(err))
		return
	}
	c.JSON(http.StatusOK, model.CommonResponse[model.ExecResult]{Success: true, Data: *res})
}

// probeExecBatch 在多台（或全部）服务器上并行执行同一条命令。
func probeExecBatch(c *gin.Context) {
	var body probeBatchBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusOK, newErrorResponse(errors.New("invalid request")))
		return
	}
	command, err := body.normalize()
	if err != nil {
		c.JSON(http.StatusOK, newErrorResponse(err))
		return
	}
	var targets []*model.Server
	if body.All {
		for _, s := range singleton.ServerShared.GetSortedList() {
			if probeCanAccess(c, s.ID) {
				targets = append(targets, s)
			}
		}
	} else {
		seen := map[uint64]bool{}
		for _, id := range body.ServerIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			s, ok := singleton.ServerShared.Get(id)
			if !ok || s == nil || !probeCanAccess(c, id) {
				c.JSON(http.StatusOK, newErrorResponse(errors.New("服务器不存在或无权访问")))
				return
			}
			targets = append(targets, s)
		}
	}
	if len(targets) == 0 {
		c.JSON(http.StatusOK, newErrorResponse(errors.New("没有选中任何服务器")))
		return
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].ID < targets[j].ID })

	ctx := singleton.WithServerControlIdentity(c.Request.Context(), getUid(c), true)
	caller, ip := probeCaller(c), c.ClientIP()
	out := make([]probeBatchItem, len(targets))
	sem := make(chan struct{}, probeExecBatchParallel)
	var wg sync.WaitGroup
	for i, s := range targets {
		out[i] = probeBatchItem{ServerID: s.ID, Name: s.Name}
		wg.Add(1)
		go func(i int, s *model.Server) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res, err := runProbeExec(ctx, caller, ip, s, command, body.probeExecBody)
			switch {
			case err != nil:
				out[i].Error = err.Error()
			case res.Error != "":
				out[i].Error = res.Error
				out[i].Result = res
			default:
				out[i].Result = res
				out[i].OK = res.ExitCode == 0 && !res.TimedOut
			}
		}(i, s)
	}
	wg.Wait()
	c.JSON(http.StatusOK, model.CommonResponse[[]probeBatchItem]{Success: true, Data: out})
}

type probeOpenServer struct {
	ID          uint64  `json:"id"`
	Name        string  `json:"name"`
	Online      bool    `json:"online"`
	CountryCode string  `json:"country_code,omitempty"`
	Platform    string  `json:"platform,omitempty"`
	Arch        string  `json:"arch,omitempty"`
	AgentVer    string  `json:"agent_version,omitempty"`
	Uptime      uint64  `json:"uptime,omitempty"`
	CPU         float64 `json:"cpu"`
	MemUsed     uint64  `json:"mem_used"`
	MemTotal    uint64  `json:"mem_total"`
	DiskUsed    uint64  `json:"disk_used"`
	DiskTotal   uint64  `json:"disk_total"`
	NetInSpeed  uint64  `json:"net_in_speed"`
	NetOutSpeed uint64  `json:"net_out_speed"`
	LastActive  string  `json:"last_active,omitempty"`
}

// probeOpenServers 给自动化调用方的精简服务器清单（不含 IP 与密钥）。
func probeOpenServers(c *gin.Context) {
	list := make([]probeOpenServer, 0)
	for _, s := range singleton.ServerShared.GetSortedList() {
		if !probeCanAccess(c, s.ID) {
			continue
		}
		rt := s.RuntimeSnapshot()
		item := probeOpenServer{ID: s.ID, Name: s.Name, Online: s.GetTaskStream() != nil}
		if !rt.LastActive.IsZero() {
			item.LastActive = rt.LastActive.Format("2006-01-02T15:04:05Z07:00")
		}
		if s.GeoIP != nil {
			item.CountryCode = s.GeoIP.CountryCode
		}
		if item.CountryCode == "" {
			item.CountryCode = probe.QualityCountry(s.ID)
		}
		if h := rt.Host; h != nil {
			item.Platform, item.Arch, item.AgentVer = h.Platform, h.Arch, h.Version
			item.MemTotal, item.DiskTotal = h.MemTotal, h.DiskTotal
		}
		if st := rt.State; st != nil {
			item.Uptime, item.CPU = st.Uptime, st.CPU
			item.MemUsed, item.DiskUsed = st.MemUsed, st.DiskUsed
			item.NetInSpeed, item.NetOutSpeed = st.NetInSpeed, st.NetOutSpeed
		}
		list = append(list, item)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	c.JSON(http.StatusOK, model.CommonResponse[[]probeOpenServer]{Success: true, Data: list})
}
