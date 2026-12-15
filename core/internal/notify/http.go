package notify

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// 调用方（core 的平台和内部接口）负责校验身份：
//
//	ServeUser    /api/v1/notifications/...（已登录用户，改变状态的请求已检查 Origin）
//	ServePublic  /api/push/{token}（快速通知 URL）、/inbound/wechat（公众号回调，签名校验）
//	ServeNotify  内部接口 POST /v1/notify（App 发通知）

const (
	userPrefix   = "/api/v1/notifications"
	maxBodyBytes = 1 << 20
)

type userKey struct{}

// ServeUser 处理当前用户的通知设置。
func (s *Service) ServeUser(w http.ResponseWriter, r *http.Request, userID int64) {
	s.user.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, userID)))
}

// ServePublic 处理公开入口。
func (s *Service) ServePublic(w http.ResponseWriter, r *http.Request) { s.public.ServeHTTP(w, r) }

// ServeNotify 处理 App 发来的通知：{user_id, title, body, url?, tag?, icon?, data?}。
func (s *Service) ServeNotify(w http.ResponseWriter, r *http.Request, appID string) {
	payload := readBody(w, r)
	userID, ok := toInt(payload["user_id"])
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "user_id is required")
		return
	}
	if appID == "" {
		appID = "default"
	}
	item, err := s.Send(r.Context(), userID, appID, text(payload["title"]), text(payload["body"]), notifyData(payload))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"notification": item})
}

// ---- 请求和回应 ----

// readBody 读 JSON 对象请求体；不是对象时返回空 map。
func readBody(w http.ResponseWriter, r *http.Request) map[string]any {
	var value map[string]any
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil || value == nil {
		return map[string]any{}
	}
	return value
}

// text 把请求里的值转成字符串；null、缺省和 false 是空串。
func text(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		if !v {
			return ""
		}
	}
	return fmt.Sprint(value)
}

// optional 返回去掉首尾空白的字符串；不是字符串时为空串。
func optional(value any) string {
	s, _ := value.(string)
	return strings.TrimSpace(s)
}

func optionalBool(value any) *bool {
	if b, ok := value.(bool); ok {
		return &b
	}
	return nil
}

func toInt(value any) (int64, bool) {
	switch v := value.(type) {
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n, err == nil
	}
	return 0, false
}

// notifyData 是通知附带的数据；url、tag、icon 可以写在外层。
func notifyData(payload map[string]any) map[string]any {
	data, _ := payload["data"].(map[string]any)
	if data == nil {
		data = map[string]any{}
	}
	for _, name := range []string{"url", "tag", "icon"} {
		if v, _ := payload[name].(string); v != "" {
			data[name] = v
		}
	}
	return data
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	w.Write(append(marshal(value), '\n'))
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

func (s *Service) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	default:
		s.log.Error("request failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "internal error")
	}
}

// reply 写出结果或错误。
func (s *Service) reply(w http.ResponseWriter, status int, key string, value any, err error) {
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, status, map[string]any{key: value})
}

func (s *Service) noContent(w http.ResponseWriter, err error) {
	if err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- 路由 ----

type userHandler func(w http.ResponseWriter, r *http.Request, userID int64)

func (s *Service) routes() {
	s.public = http.NewServeMux()
	s.public.HandleFunc("GET /api/push/{token}", s.quickPush)
	s.public.HandleFunc("POST /api/push/{token}", s.quickPush)
	s.public.HandleFunc("GET /inbound/wechat", s.wechat)
	s.public.HandleFunc("POST /inbound/wechat", s.wechat)

	s.user = http.NewServeMux()
	route := func(method, path string, fn userHandler) {
		s.user.HandleFunc(method+" "+userPrefix+path, func(w http.ResponseWriter, r *http.Request) {
			fn(w, r, r.Context().Value(userKey{}).(int64))
		})
	}
	route("GET", "/config", s.publicConfig)
	route("GET", "/history", s.getHistory)
	route("POST", "/test", s.sendTest)
	route("GET", "/endpoints", s.getEndpoints)
	route("POST", "/endpoints", s.postEndpoint)
	route("PATCH", "/endpoints/{id}", s.patchEndpoint)
	route("DELETE", "/endpoints/{id}", s.removeEndpoint)
	route("GET", "/endpoints/{id}/routes", s.getRoutes)
	route("POST", "/endpoints/{id}/routes", s.postRoute)
	route("PATCH", "/routes/{id}", s.patchRoute)
	route("DELETE", "/routes/{id}", s.removeRoute)
	route("GET", "/delivery-settings", s.getDeliverySettings)
	route("PUT", "/delivery-settings", s.putDeliverySettings)
	route("DELETE", "/delivery-settings", s.removeDeliverySettings)
	route("GET", "/quick-endpoint", s.getQuickEndpoint)
	route("POST", "/quick-endpoint", s.postQuickEndpoint)
	route("GET", "/ilink/qr", s.ilinkQR)
	route("GET", "/ilink/qr/{qrcode}/status", s.ilinkQRStatus)
	route("POST", "/ilink/bind", s.ilinkBind)
	route("GET", "/telegram/botinfo", s.telegramBotInfo)
	route("POST", "/telegram/bind", s.telegramBind)
}

// ---- 公开入口 ----

func (s *Service) quickPush(w http.ResponseWriter, r *http.Request) {
	var payload map[string]any
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType == "application/json" || strings.HasSuffix(contentType, "+json") {
		payload = readBody(w, r)
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if err := r.ParseMultipartForm(maxBodyBytes); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid form body")
			return
		}
		payload = map[string]any{}
		for name := range r.Form {
			payload[name] = r.Form.Get(name)
		}
	}
	body := text(payload["body"])
	if body == "" {
		body = text(payload["msg"])
	}
	appID := strings.TrimSpace(text(payload["app_id"]))
	if appID == "" {
		appID = "default"
	}
	if len([]rune(appID)) > 120 {
		writeError(w, http.StatusBadRequest, "invalid_request", "app_id is too long")
		return
	}
	item, err := s.sendQuick(r.Context(), r.PathValue("token"), appID, text(payload["title"]), body, notifyData(payload))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": 0, "notification": item})
}

type wechatMessage struct {
	Type    string `xml:"MsgType"`
	From    string `xml:"FromUserName"`
	To      string `xml:"ToUserName"`
	Content string `xml:"Content"`
	ID      string `xml:"MsgId"`
}

func (s *Service) wechat(w http.ResponseWriter, r *http.Request) {
	token := s.config.WeChatToken
	q := r.URL.Query()
	parts := []string{token, q.Get("timestamp"), q.Get("nonce")}
	slices.Sort(parts)
	sum := sha1.Sum([]byte(strings.Join(parts, "")))
	if token == "" || subtle.ConstantTimeCompare([]byte(q.Get("signature")), []byte(hex.EncodeToString(sum[:]))) != 1 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method == http.MethodGet {
		io.WriteString(w, q.Get("echostr"))
		return
	}
	// 不处理的消息和处理失败都回 success，避免公众号重试。
	answer := "success"
	defer func() { io.WriteString(w, answer) }()

	var m wechatMessage
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err == nil {
		err = xml.NewDecoder(bytes.NewReader(data)).Decode(&m)
	}
	if err != nil {
		s.log.Error("WeChat inbound message failed", "error", err)
		return
	}
	if m.Type != "text" {
		return
	}
	if m.From == "" {
		m.From = q.Get("openid")
	}
	if m.ID == "" {
		m.ID = "wechat-" + q.Get("timestamp") + "-" + m.From
	}
	endpoint, err := queryOne(r.Context(), s.db, `SELECT id FROM notification_endpoints
		WHERE channel = 'wechat' AND enabled = 1 AND json_extract(endpoint_json, '$.openid') = ?`, m.From)
	if err != nil {
		s.log.Error("WeChat inbound message failed", "error", err)
		return
	}
	if endpoint == nil {
		answer = wechatReply(m.From, m.To, "未登记的微信账号 "+m.From+"，请到 MoEngine 控制台绑定该 openid")
		return
	}
	reply, err := s.dispatch(r.Context(), inboundMessage{
		endpointID: endpoint.str("id"), channel: "wechat", externalID: m.ID, text: m.Content, senderID: m.From,
		raw: marshal(map[string]string{"openid": m.From, "msg_type": "text"}),
	})
	if err != nil {
		s.log.Error("WeChat inbound dispatch failed", "error", err)
		reply = inboundFailedReply
	}
	if reply != "" {
		answer = wechatReply(m.From, m.To, reply)
	}
}

var xmlText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func wechatReply(to, from, content string) string {
	cdata := func(v string) string { return "<![CDATA[" + strings.ReplaceAll(v, "]]>", "]]]]><![CDATA[>") + "]]>" }
	return "<xml><ToUserName>" + cdata(to) + "</ToUserName><FromUserName>" + cdata(from) + "</FromUserName>" +
		"<CreateTime>" + strconv.FormatInt(time.Now().Unix(), 10) + "</CreateTime><MsgType><![CDATA[text]]></MsgType>" +
		"<Content>" + xmlText.Replace(content) + "</Content></xml>"
}

// ---- 当前用户的通知设置 ----

func (s *Service) publicConfig(w http.ResponseWriter, r *http.Request, _ int64) {
	c := s.config
	channels := []map[string]any{}
	for _, ch := range s.channels {
		channels = append(channels, map[string]any{"name": ch.name(), "capabilities": ch.capabilities()})
	}
	inbound := map[string][]map[string]any{}
	for _, d := range s.declarations() {
		var prefix any
		if d.Prefix != "" {
			prefix = d.Prefix
		}
		inbound[d.AppID] = append(inbound[d.AppID], map[string]any{"path": d.Path, "prefix": prefix, "fallback": d.Fallback})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"vapid_public_key": c.VAPIDPublic,
		"vapid_configured": c.VAPIDPublic != "" && c.VAPIDPrivate != "",
		"wecom_configured": c.WeComCorpID != "" && c.WeComCorpSecret != "" && c.WeComAgentID != 0,
		"ilink_base_url":   c.ILinkBaseURL,
		"channels":         channels,
		"inbound":          inbound,
	})
}

func (s *Service) getHistory(w http.ResponseWriter, r *http.Request, uid int64) {
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			s.fail(w, invalid("limit must be a number"))
			return
		}
		limit = n
	}
	items, err := s.history(r.Context(), uid, limit)
	s.reply(w, http.StatusOK, "notifications", items, err)
}

func (s *Service) sendTest(w http.ResponseWriter, r *http.Request, uid int64) {
	payload := readBody(w, r)
	title, body := text(payload["title"]), text(payload["body"])
	if title == "" {
		title = "测试通知"
	}
	if body == "" {
		body = "这是一条来自 MoEngine 的测试通知。"
	}
	item, err := s.Send(r.Context(), uid, "default", title, body, nil)
	s.reply(w, http.StatusCreated, "notification", item, err)
}

func (s *Service) getEndpoints(w http.ResponseWriter, r *http.Request, uid int64) {
	items, err := s.listEndpoints(r.Context(), uid)
	s.reply(w, http.StatusOK, "endpoints", items, err)
}

func (s *Service) postEndpoint(w http.ResponseWriter, r *http.Request, uid int64) {
	var payload struct {
		Channel    any             `json:"channel"`
		DeviceName any             `json:"device_name"`
		Endpoint   json.RawMessage `json:"endpoint"`
		InstanceID *string         `json:"channel_instance_id"`
	}
	json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&payload)
	// 按请求里的键顺序压缩保存：重复登记靠内容相同来识别。
	var endpoint bytes.Buffer
	if json.Compact(&endpoint, payload.Endpoint) != nil || !bytes.HasPrefix(endpoint.Bytes(), []byte("{")) {
		endpoint.Reset()
		endpoint.WriteString("{}")
	}
	instance := "default"
	if payload.InstanceID != nil {
		instance = *payload.InstanceID
	}
	item, err := s.registerEndpoint(r.Context(), uid, "moengine-console", text(payload.Channel), text(payload.DeviceName), endpoint.Bytes(), instance)
	s.reply(w, http.StatusCreated, "endpoint", item, err)
}

func (s *Service) patchEndpoint(w http.ResponseWriter, r *http.Request, uid int64) {
	id := r.PathValue("id")
	current, err := s.endpoint(r.Context(), uid, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	payload := readBody(w, r)
	patch := endpointPatch{enabled: optionalBool(payload["enabled"]), keepAlive: optionalBool(payload["keep_alive"])}
	if name := optional(payload["device_name"]); name != "" {
		patch.deviceName = &name
	}
	item, err := s.updateEndpoint(r.Context(), uid, id, patch)
	if err != nil {
		s.fail(w, err)
		return
	}
	switch current.str("channel") {
	case "ilink":
		var e ilinkEndpoint
		json.Unmarshal([]byte(current.str("endpoint_json")), &e)
		s.ilink.sync(e.BotUserID, item["keep_alive"].(bool), item["enabled"].(bool))
	case "telegram":
		var e telegramEndpoint
		json.Unmarshal([]byte(current.str("endpoint_json")), &e)
		s.telegram.sync(e.BotToken)
	}
	writeJSON(w, http.StatusOK, map[string]any{"endpoint": item})
}

func (s *Service) removeEndpoint(w http.ResponseWriter, r *http.Request, uid int64) {
	id := r.PathValue("id")
	current, err := s.endpoint(r.Context(), uid, id)
	if err == nil {
		err = s.deleteEndpoint(r.Context(), uid, id)
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	switch current.str("channel") {
	case "ilink":
		var e ilinkEndpoint
		json.Unmarshal([]byte(current.str("endpoint_json")), &e)
		s.ilink.remove(e.BotUserID)
	case "telegram":
		var e telegramEndpoint
		json.Unmarshal([]byte(current.str("endpoint_json")), &e)
		s.telegram.removeUser(uid, e.BotToken)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) getRoutes(w http.ResponseWriter, r *http.Request, uid int64) {
	items, err := s.listRoutes(r.Context(), uid, r.PathValue("id"))
	s.reply(w, http.StatusOK, "routes", items, err)
}

func routePath(payload map[string]any) string {
	if path := optional(payload["path"]); path != "" {
		return path
	}
	return optional(payload["handler_name"])
}

func (s *Service) postRoute(w http.ResponseWriter, r *http.Request, uid int64) {
	payload := readBody(w, r)
	item, err := s.createRoute(r.Context(), uid, r.PathValue("id"), routeSpec{
		prefix: optional(payload["prefix"]), appID: text(payload["target_app_id"]), path: routePath(payload),
		stripPrefix: payload["strip_prefix"] != false, fallback: payload["is_fallback"] == true,
	})
	s.reply(w, http.StatusCreated, "route", item, err)
}

func (s *Service) patchRoute(w http.ResponseWriter, r *http.Request, uid int64) {
	payload := readBody(w, r)
	item, err := s.updateRoute(r.Context(), uid, r.PathValue("id"), routePatch{
		prefix: optional(payload["prefix"]), appID: optional(payload["target_app_id"]), path: routePath(payload),
		stripPrefix: optionalBool(payload["strip_prefix"]), enabled: optionalBool(payload["enabled"]),
	})
	s.reply(w, http.StatusOK, "route", item, err)
}

func (s *Service) removeRoute(w http.ResponseWriter, r *http.Request, uid int64) {
	s.noContent(w, s.deleteRoute(r.Context(), uid, r.PathValue("id")))
}

func (s *Service) getDeliverySettings(w http.ResponseWriter, r *http.Request, uid int64) {
	endpoints, sources, err := s.deliverySettings(r.Context(), uid)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"endpoints": endpoints, "sources": sources})
}

func (s *Service) putDeliverySettings(w http.ResponseWriter, r *http.Request, uid int64) {
	payload := readBody(w, r)
	endpoints, _ := payload["endpoints"].(map[string]any)
	item, err := s.replacePreferences(r.Context(), uid, text(payload["app_id"]), endpoints)
	s.reply(w, http.StatusOK, "source", item, err)
}

func (s *Service) removeDeliverySettings(w http.ResponseWriter, r *http.Request, uid int64) {
	s.noContent(w, s.deletePreferences(r.Context(), uid, text(readBody(w, r)["app_id"])))
}

func (s *Service) getQuickEndpoint(w http.ResponseWriter, r *http.Request, uid int64) {
	item, err := s.quickEndpoint(r.Context(), uid)
	s.reply(w, http.StatusOK, "endpoint", item, err)
}

func (s *Service) postQuickEndpoint(w http.ResponseWriter, r *http.Request, uid int64) {
	item, err := s.rotateQuickEndpoint(r.Context(), uid)
	s.reply(w, http.StatusOK, "endpoint", item, err)
}

// ---- 渠道绑定 ----

func (s *Service) ilinkQR(w http.ResponseWriter, r *http.Request, _ int64) {
	qr, err := s.ilink.fetchQR(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "ilink_error", err.Error())
		return
	}
	qr["base_url"] = s.config.ILinkBaseURL
	writeJSON(w, http.StatusOK, qr)
}

func (s *Service) ilinkQRStatus(w http.ResponseWriter, r *http.Request, _ int64) {
	status, err := s.ilink.pollQR(r.Context(), r.PathValue("qrcode"))
	if err != nil {
		writeError(w, http.StatusBadGateway, "ilink_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Service) ilinkBind(w http.ResponseWriter, r *http.Request, uid int64) {
	payload := readBody(w, r)
	e := ilinkEndpoint{
		Token: text(payload["bot_token"]), AccountID: text(payload["ilink_bot_id"]),
		BotUserID: text(payload["ilink_user_id"]), BaseURL: text(payload["base_url"]),
	}
	if e.BaseURL == "" {
		e.BaseURL = s.config.ILinkBaseURL
	}
	if e.Token == "" || e.AccountID == "" || e.BotUserID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "bot credentials are incomplete")
		return
	}
	name := optional(payload["device_name"])
	if name == "" {
		name = "微信 iLink · " + e.AccountID
	}
	if !validDeviceName(name) {
		writeError(w, http.StatusBadRequest, "invalid_request", "device_name is too long")
		return
	}
	id, created, err := s.ilink.add(r.Context(), e, uid, name)
	if err == nil && created {
		err = s.ensureRoutes(r.Context(), id)
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	item, err := s.endpointByID(r.Context(), uid, id)
	s.reply(w, http.StatusCreated, "endpoint", item, err)
}

func (s *Service) telegramBotInfo(w http.ResponseWriter, r *http.Request, _ int64) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "bot token is required")
		return
	}
	info, err := s.telegram.getMe(r.Context(), token)
	if err != nil {
		writeError(w, http.StatusBadGateway, "telegram_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Service) telegramBind(w http.ResponseWriter, r *http.Request, uid int64) {
	payload := readBody(w, r)
	token := strings.TrimSpace(text(payload["bot_token"]))
	if token == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "bot token is required")
		return
	}
	name := optional(payload["device_name"])
	if name == "" {
		name = "Telegram Bot"
	}
	if !validDeviceName(name) {
		writeError(w, http.StatusBadRequest, "invalid_request", "device_name is too long")
		return
	}
	result, err := s.telegram.issueBindCode(r.Context(), token, uid, name)
	if err != nil {
		writeError(w, http.StatusBadGateway, "telegram_error", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, result)
}
