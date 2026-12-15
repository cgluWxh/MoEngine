package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// inboundFailedReply 是 App 处理 inbound 消息失败时回给用户的话。
const inboundFailedReply = "消息处理失败，请稍后再试。"

// ensureDeclaredRoutes 给所有启用的 endpoint 补上 moe.yaml 声明的路由。
func (s *Service) ensureDeclaredRoutes(ctx context.Context) error {
	rows, err := query(ctx, s.db, `SELECT id FROM notification_endpoints WHERE enabled=1`)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := s.ensureRoutes(ctx, r.str("id")); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ensureRoutes(ctx context.Context, endpointID string) error {
	declarations := s.declarations()
	now := time.Now().Unix()
	return s.tx(ctx, func(tx *sql.Tx) error {
		endpoint, err := queryOne(ctx, tx, `SELECT capabilities_json FROM notification_endpoints WHERE id=?`, endpointID)
		if err != nil || endpoint == nil || !slices.Contains(capabilities(endpoint.str("capabilities_json")), "inbound") {
			return err
		}
		for _, d := range declarations {
			var exists row
			var prefix any
			if d.Fallback {
				exists, err = queryOne(ctx, tx, `SELECT 1 FROM inbound_routes WHERE endpoint_id=? AND is_fallback=1`, endpointID)
			} else {
				prefix = d.Prefix
				exists, err = queryOne(ctx, tx, `SELECT 1 FROM inbound_routes WHERE endpoint_id=? AND prefix=? AND target_app_id=? AND handler_name=?`,
					endpointID, d.Prefix, d.AppID, d.Path)
			}
			if err != nil {
				return err
			}
			if exists != nil {
				continue
			}
			if _, err := exec(ctx, tx, `INSERT INTO inbound_routes(
					id, endpoint_id, prefix, target_app_id, handler_name, strip_prefix, is_fallback, priority, enabled, created_at, updated_at
				) VALUES (?, ?, ?, ?, ?, 1, ?, 0, 1, ?, ?)`,
				newID("mr_", 18), endpointID, prefix, d.AppID, d.Path, boolInt(d.Fallback), now, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) listRoutes(ctx context.Context, userID int64, endpointID string) ([]row, error) {
	return query(ctx, s.db, `SELECT r.* FROM inbound_routes r JOIN notification_endpoints e ON e.id=r.endpoint_id
		WHERE r.endpoint_id=? AND e.user_id=? ORDER BY r.is_fallback, length(r.prefix) DESC, r.priority DESC`, endpointID, userID)
}

func (s *Service) route(ctx context.Context, userID int64, routeID string) (row, error) {
	r, err := queryOne(ctx, s.db, `SELECT r.* FROM inbound_routes r JOIN notification_endpoints e ON e.id=r.endpoint_id
		WHERE r.id=? AND e.user_id=?`, routeID, userID)
	if err == nil && r == nil {
		err = notFound(routeID)
	}
	return r, err
}

type routeSpec struct {
	prefix      string
	appID       string
	path        string
	stripPrefix bool
	fallback    bool
}

func (s *Service) createRoute(ctx context.Context, userID int64, endpointID string, spec routeSpec) (row, error) {
	if !spec.fallback && spec.prefix == "" {
		return nil, invalid("A non-fallback inbound route requires a prefix")
	}
	if !s.declaresPath(spec.appID, spec.path) {
		return nil, invalid("Unknown inbound handler")
	}
	now := time.Now().Unix()
	id := newID("mr_", 18)
	err := s.tx(ctx, func(tx *sql.Tx) error {
		endpoint, err := queryOne(ctx, tx, `SELECT capabilities_json FROM notification_endpoints WHERE id=? AND user_id=?`, endpointID, userID)
		if err != nil {
			return err
		}
		if endpoint == nil {
			return notFound(endpointID)
		}
		if !slices.Contains(capabilities(endpoint.str("capabilities_json")), "inbound") {
			return invalid("Endpoint does not support inbound messages")
		}
		var prefix any
		if spec.fallback {
			duplicate, err := queryOne(ctx, tx, `SELECT 1 FROM inbound_routes WHERE endpoint_id=? AND is_fallback=1`, endpointID)
			if err != nil {
				return err
			}
			if duplicate != nil {
				return invalid("This channel already has a fallback route")
			}
		} else {
			prefix = spec.prefix
			duplicate, err := queryOne(ctx, tx, `SELECT 1 FROM inbound_routes WHERE endpoint_id=? AND is_fallback=0 AND prefix=?`, endpointID, spec.prefix)
			if err != nil {
				return err
			}
			if duplicate != nil {
				return invalid("A route with prefix '%s' already exists", spec.prefix)
			}
		}
		_, err = exec(ctx, tx, `INSERT INTO inbound_routes(id, endpoint_id, prefix, target_app_id, handler_name,
				strip_prefix, is_fallback, priority, enabled, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0, 1, ?, ?)`,
			id, endpointID, prefix, spec.appID, spec.path, boolInt(spec.stripPrefix), boolInt(spec.fallback), now, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.route(ctx, userID, id)
}

// routePatch 的空字符串和 nil 表示不修改。
type routePatch struct {
	prefix      string
	appID       string
	path        string
	stripPrefix *bool
	enabled     *bool
}

func (s *Service) updateRoute(ctx context.Context, userID int64, routeID string, patch routePatch) (row, error) {
	current, err := s.route(ctx, userID, routeID)
	if err != nil {
		return nil, err
	}
	appID, path := current.str("target_app_id"), current.str("handler_name")
	if patch.appID != "" {
		appID = patch.appID
	}
	if patch.path != "" {
		path = patch.path
	}
	if !s.declaresPath(appID, path) {
		return nil, invalid("Unknown inbound handler")
	}
	assignments := []string{"target_app_id=?", "handler_name=?", "updated_at=?"}
	values := []any{appID, path, time.Now().Unix()}
	if patch.prefix != "" && current.int("is_fallback") == 0 {
		assignments, values = append(assignments, "prefix=?"), append(values, patch.prefix)
	}
	if patch.stripPrefix != nil {
		assignments, values = append(assignments, "strip_prefix=?"), append(values, boolInt(*patch.stripPrefix))
	}
	if patch.enabled != nil {
		assignments, values = append(assignments, "enabled=?"), append(values, boolInt(*patch.enabled))
	}
	values = append(values, routeID)
	if _, err := exec(ctx, s.db, `UPDATE inbound_routes SET `+strings.Join(assignments, ", ")+` WHERE id=?`, values...); err != nil {
		return nil, err
	}
	return s.route(ctx, userID, routeID)
}

func (s *Service) deleteRoute(ctx context.Context, userID int64, routeID string) error {
	n, err := exec(ctx, s.db, `DELETE FROM inbound_routes WHERE id=? AND endpoint_id IN
		(SELECT id FROM notification_endpoints WHERE user_id=?)`, routeID, userID)
	if err == nil && n != 1 {
		err = notFound(routeID)
	}
	return err
}

// inboundMessage 是渠道收到的一条文本消息。
type inboundMessage struct {
	endpointID string
	channel    string
	externalID string
	text       string
	senderID   string
	raw        json.RawMessage
}

// dispatch 按 endpoint 的路由把消息交给 App 后端，返回回复文本。同一条消息只处理一次。
func (s *Service) dispatch(ctx context.Context, m inboundMessage) (string, error) {
	var userID int64
	var route row
	receiptID := newID("mi_", 18)
	duplicate := false
	err := s.tx(ctx, func(tx *sql.Tx) error {
		endpoint, err := queryOne(ctx, tx, `SELECT user_id FROM notification_endpoints WHERE id=? AND enabled=1`, m.endpointID)
		if err != nil {
			return err
		}
		if endpoint == nil {
			return notFound(m.endpointID)
		}
		userID = endpoint.int("user_id")
		seen, err := queryOne(ctx, tx, `SELECT status FROM inbound_receipts WHERE channel=? AND endpoint_id=? AND external_message_id=?`,
			m.channel, m.endpointID, m.externalID)
		if err != nil || seen != nil {
			duplicate = seen != nil
			return err
		}
		routes, err := query(ctx, tx, `SELECT * FROM inbound_routes WHERE endpoint_id=? AND enabled=1
			ORDER BY is_fallback, length(prefix) DESC, priority DESC`, m.endpointID)
		if err != nil {
			return err
		}
		// 排序后 fallback 在最后：第一个匹配前缀的，或者 fallback。
		for _, r := range routes {
			if r.int("is_fallback") != 0 || strings.HasPrefix(m.text, r.str("prefix")) {
				route = r
				break
			}
		}
		var routeID any
		status := "unrouted"
		if route != nil {
			routeID, status = route["id"], "routing"
		}
		_, err = exec(ctx, tx, `INSERT INTO inbound_receipts(id, channel, endpoint_id, external_message_id, received_at, route_id, status)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, receiptID, m.channel, m.endpointID, m.externalID, time.Now().Unix(), routeID, status)
		return err
	})
	if err != nil || duplicate || route == nil {
		return "", err
	}
	text := m.text
	if route.int("strip_prefix") != 0 && route.str("prefix") != "" {
		text = strings.TrimPrefix(text, route.str("prefix"))
	}
	raw := m.raw
	if raw == nil {
		raw = json.RawMessage("{}")
	}
	// route 的 handler_name 是 moe.yaml 里 inbound 的 path。
	reply, err := s.apps.Invoke(ctx, route.str("target_app_id"), route.str("handler_name"), userID, marshal(map[string]any{
		"text": text, "channel": m.channel, "endpoint_id": m.endpointID, "sender_id": m.senderID,
		"external_message_id": m.externalID, "prefix": route["prefix"], "raw": raw,
	}))
	// 结果要记下来，即使模块正在停止。
	record := context.WithoutCancel(ctx)
	if err != nil {
		if _, e := exec(record, s.db, `UPDATE inbound_receipts SET status='failed', error=? WHERE id=?`, truncate(err.Error(), 2000), receiptID); e != nil {
			s.log.Error("record inbound failure", "error", e)
		}
		return "", err
	}
	_, err = exec(record, s.db, `UPDATE inbound_receipts SET status='handled' WHERE id=?`, receiptID)
	return reply, err
}
