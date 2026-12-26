package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const hidden = "••••••••"

func capabilities(raw string) []string {
	var list []string
	json.Unmarshal([]byte(raw), &list)
	return list
}

// endpointView 是返回给控制台的 endpoint，bot 的 token 和自定义 URL 里的 key 不外露。
func endpointView(r row) map[string]any {
	var endpoint any = json.RawMessage(r.str("endpoint_json"))
	secret := map[string]string{"ilink": "token", "telegram": "bot_token"}[r.str("channel")]
	if r.str("channel") == "url" {
		var e urlEndpoint
		json.Unmarshal([]byte(r.str("endpoint_json")), &e)
		endpoint = urlEndpoint{maskURL(e.URL)}
	}
	if secret != "" {
		var fields map[string]any
		if json.Unmarshal([]byte(r.str("endpoint_json")), &fields) == nil {
			if token, _ := fields[secret].(string); token != "" {
				fields[secret] = hidden
			}
			endpoint = fields
		}
	}
	return map[string]any{
		"id": r["id"], "user_id": r["user_id"], "app_id": r["app_id"],
		"channel": r["channel"], "channel_instance_id": r["channel_instance_id"],
		"device_name": r["device_name"], "capabilities": capabilities(r.str("capabilities_json")),
		"endpoint": endpoint, "enabled": r.int("enabled") != 0, "keep_alive": r.int("keep_alive") != 0,
		"created_at": r["created_at"], "updated_at": r["updated_at"],
		"last_success_at": r["last_success_at"], "last_failure_at": r["last_failure_at"],
	}
}

func (s *Service) endpointRows(ctx context.Context, q querier, userID int64) ([]row, error) {
	return query(ctx, q, `SELECT * FROM notification_endpoints WHERE user_id = ? ORDER BY created_at DESC`, userID)
}

func (s *Service) listEndpoints(ctx context.Context, userID int64) ([]map[string]any, error) {
	rows, err := s.endpointRows(ctx, s.db, userID)
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		result = append(result, endpointView(r))
	}
	return result, nil
}

// endpoint 返回用户自己的一个 endpoint。
func (s *Service) endpoint(ctx context.Context, userID int64, id string) (row, error) {
	r, err := queryOne(ctx, s.db, `SELECT * FROM notification_endpoints WHERE id = ? AND user_id = ?`, id, userID)
	if err == nil && r == nil {
		err = notFound("endpoint not found")
	}
	return r, err
}

func (s *Service) endpointByID(ctx context.Context, userID int64, id string) (map[string]any, error) {
	r, err := s.endpoint(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	return endpointView(r), nil
}

func validDeviceName(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= 120
}

// registerEndpoint 登记 Web Push 订阅、企业微信用户、公众号 openid 等。内容相同的重复登记只更新原记录。
func (s *Service) registerEndpoint(ctx context.Context, userID int64, appID, channelName, deviceName string, endpoint []byte, instanceID string) (map[string]any, error) {
	driver := s.channel(channelName)
	if driver == nil {
		return nil, invalid("Unknown notification channel: %s", channelName)
	}
	if channelName == "telegram" {
		return nil, invalid("Telegram endpoints are bound through the bot bind flow")
	}
	if !validDeviceName(deviceName) {
		return nil, invalid("device_name must be between 1 and 120 characters")
	}
	if channelName == "url" {
		if err := validURLEndpoint(endpoint); err != nil {
			return nil, err
		}
	}
	serialized := string(endpoint)
	caps := string(marshal(driver.capabilities()))
	now := time.Now().Unix()
	var id string
	isNew := false
	err := s.tx(ctx, func(tx *sql.Tx) error {
		existing, err := queryOne(ctx, tx, `SELECT id FROM notification_endpoints WHERE user_id = ? AND channel = ? AND endpoint_json = ?`, userID, channelName, serialized)
		if err != nil {
			return err
		}
		if existing != nil {
			id = existing.str("id")
		} else {
			id, isNew = newID("me_", 18), true
		}
		_, err = exec(ctx, tx, `INSERT INTO notification_endpoints(
				id, user_id, app_id, channel, channel_instance_id, device_name,
				capabilities_json, endpoint_json, enabled, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				app_id=excluded.app_id, channel_instance_id=excluded.channel_instance_id,
				device_name=excluded.device_name, capabilities_json=excluded.capabilities_json,
				endpoint_json=excluded.endpoint_json, enabled=1, updated_at=excluded.updated_at`,
			id, userID, appID, channelName, instanceID, strings.TrimSpace(deviceName), caps, serialized, now, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	if isNew {
		if err := s.ensureRoutes(ctx, id); err != nil {
			return nil, err
		}
	}
	return s.endpointByID(ctx, userID, id)
}

type endpointPatch struct {
	deviceName *string
	enabled    *bool
	keepAlive  *bool
}

func (s *Service) updateEndpoint(ctx context.Context, userID int64, id string, patch endpointPatch) (map[string]any, error) {
	assignments := []string{}
	values := []any{}
	set := func(column string, value any) {
		assignments = append(assignments, column+" = ?")
		values = append(values, value)
	}
	if patch.deviceName != nil {
		if !validDeviceName(*patch.deviceName) {
			return nil, invalid("invalid device_name")
		}
		set("device_name", strings.TrimSpace(*patch.deviceName))
	}
	if patch.enabled != nil {
		set("enabled", boolInt(*patch.enabled))
	}
	if patch.keepAlive != nil {
		set("keep_alive", boolInt(*patch.keepAlive))
	}
	set("updated_at", time.Now().Unix())
	values = append(values, id, userID)
	n, err := exec(ctx, s.db, `UPDATE notification_endpoints SET `+strings.Join(assignments, ", ")+` WHERE id = ? AND user_id = ?`, values...)
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, notFound(id)
	}
	return s.endpointByID(ctx, userID, id)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Service) deleteEndpoint(ctx context.Context, userID int64, id string) error {
	n, err := exec(ctx, s.db, `DELETE FROM notification_endpoints WHERE id = ? AND user_id = ?`, id, userID)
	if err == nil && n != 1 {
		err = notFound(id)
	}
	return err
}

// ---- 通知分配 ----

type source struct {
	AppID       string          `json:"app_id"`
	DisplayName string          `json:"display_name"`
	Installed   bool            `json:"installed"`
	Configured  bool            `json:"configured"`
	Deletable   bool            `json:"deletable"`
	Endpoints   map[string]bool `json:"endpoints"`
}

// deliverySettings 返回每个来源（App）的通知发到哪些 endpoint。
func (s *Service) deliverySettings(ctx context.Context, userID int64) ([]map[string]any, []source, error) {
	all, err := s.endpointRows(ctx, s.db, userID)
	if err != nil {
		return nil, nil, err
	}
	endpoints := []map[string]any{}
	ids := []string{}
	for _, r := range all {
		if !slices.Contains(capabilities(r.str("capabilities_json")), "outbound") {
			continue
		}
		ids = append(ids, r.str("id"))
		endpoints = append(endpoints, map[string]any{
			"id": r["id"], "channel": r["channel"], "device_name": r["device_name"], "enabled": r.int("enabled") != 0,
		})
	}
	rows, err := query(ctx, s.db, `SELECT app_id, endpoint_id, enabled FROM notification_endpoint_preferences WHERE user_id=? ORDER BY app_id, endpoint_id`, userID)
	if err != nil {
		return nil, nil, err
	}
	preferences := map[string]map[string]bool{}
	for _, r := range rows {
		app, endpoint := r.str("app_id"), r.str("endpoint_id")
		if !slices.Contains(ids, endpoint) {
			continue
		}
		if preferences[app] == nil {
			preferences[app] = map[string]bool{}
		}
		preferences[app][endpoint] = r.int("enabled") != 0
	}
	installed := s.appIDs()
	appIDs := map[string]bool{"default": true, ChatSource: true}
	for id := range installed {
		appIDs[id] = true
	}
	for id := range preferences {
		appIDs[id] = true
	}
	sources := []source{}
	for appID := range appIDs {
		exact := preferences[appID]
		effective := map[string]bool{}
		for _, id := range ids {
			enabled, ok := exact[id]
			if !ok {
				enabled, ok = preferences["default"][id]
			}
			effective[id] = enabled || !ok
		}
		name := "默认来源"
		if appID != "default" {
			name = s.displayName(appID)
		}
		sources = append(sources, source{
			AppID: appID, DisplayName: name, Installed: installed[appID], Configured: len(exact) > 0,
			Deletable: appID != "default" && appID != ChatSource && !installed[appID], Endpoints: effective,
		})
	}
	// 默认来源在最前，然后是已安装的 App，再按名字。
	sort.Slice(sources, func(i, j int) bool {
		a, b := sources[i], sources[j]
		if (a.AppID == "default") != (b.AppID == "default") {
			return a.AppID == "default"
		}
		if a.Installed != b.Installed {
			return a.Installed
		}
		an, bn := strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)
		if an != bn {
			return an < bn
		}
		return a.AppID < b.AppID
	})
	return endpoints, sources, nil
}

func preferenceAppID(appID string) (string, error) {
	appID = strings.TrimSpace(appID)
	if appID == "" || utf8.RuneCountInString(appID) > 120 {
		return "", invalid("app_id must be between 1 and 120 characters")
	}
	return appID, nil
}

func (s *Service) replacePreferences(ctx context.Context, userID int64, appID string, endpoints map[string]any) (*source, error) {
	appID, err := preferenceAppID(appID)
	if err != nil {
		return nil, err
	}
	enabled := map[string]bool{}
	for id, value := range endpoints {
		b, ok := value.(bool)
		if !ok {
			return nil, invalid("endpoints must map endpoint ids to booleans")
		}
		enabled[id] = b
	}
	now := time.Now().Unix()
	err = s.tx(ctx, func(tx *sql.Tx) error {
		rows, err := s.endpointRows(ctx, tx, userID)
		if err != nil {
			return err
		}
		outbound := 0
		for _, r := range rows {
			if !slices.Contains(capabilities(r.str("capabilities_json")), "outbound") {
				continue
			}
			outbound++
			if _, ok := enabled[r.str("id")]; !ok {
				return invalid("endpoints must include every outbound endpoint")
			}
		}
		if outbound == 0 {
			return invalid("register an outbound endpoint before adding a source")
		}
		if outbound != len(enabled) {
			return invalid("endpoints must include every outbound endpoint")
		}
		if _, err := exec(ctx, tx, `DELETE FROM notification_endpoint_preferences WHERE user_id=? AND app_id=?`, userID, appID); err != nil {
			return err
		}
		for id, value := range enabled {
			if _, err := exec(ctx, tx, `INSERT INTO notification_endpoint_preferences(user_id, app_id, endpoint_id, enabled, updated_at)
				VALUES (?, ?, ?, ?, ?)`, userID, appID, id, boolInt(value), now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	_, sources, err := s.deliverySettings(ctx, userID)
	if err != nil {
		return nil, err
	}
	for i := range sources {
		if sources[i].AppID == appID {
			return &sources[i], nil
		}
	}
	return nil, notFound(appID)
}

func (s *Service) deletePreferences(ctx context.Context, userID int64, appID string) error {
	appID, err := preferenceAppID(appID)
	if err != nil {
		return err
	}
	if appID == "default" || appID == ChatSource {
		return invalid("system preferences cannot be deleted")
	}
	if s.appIDs()[appID] {
		return invalid("installed app preferences cannot be deleted")
	}
	n, err := exec(ctx, s.db, `DELETE FROM notification_endpoint_preferences WHERE user_id=? AND app_id=?`, userID, appID)
	if err == nil && n == 0 {
		err = notFound(appID)
	}
	return err
}
