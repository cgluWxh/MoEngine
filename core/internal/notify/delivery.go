package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// retryDelays 是第 1、2、3、4 次失败后到下次尝试的时间，之后放弃。
var retryDelays = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, time.Hour}

type delivery struct {
	id, notificationID, endpointID string
	channel                        string
	endpoint                       []byte
	attempts                       int
	note                           notification
}

func (s *Service) deliveryLoop() {
	for s.ctx.Err() == nil {
		d, err := s.claim(s.ctx, time.Now())
		if err != nil && s.ctx.Err() == nil {
			s.log.Error("claim delivery failed", "error", err)
		}
		if d == nil {
			sleep(s.ctx, deliveryPoll)
			continue
		}
		// 已经认领的投递做完再退出，不随模块停止而取消（各渠道自己有超时）。
		if err := s.deliver(context.Background(), d); err != nil {
			s.log.Error("record delivery result", "delivery", d.id, "error", err)
		}
	}
}

// claim 取一条到期的投递并标成 sending；没有时返回 nil。
func (s *Service) claim(ctx context.Context, now time.Time) (*delivery, error) {
	var d *delivery
	err := s.tx(ctx, func(tx *sql.Tx) error {
		r, err := queryOne(ctx, tx, `
			SELECT d.id, d.notification_id, d.endpoint_id, d.attempt_count, e.channel, e.endpoint_json,
			       n.app_id, n.title, n.body, n.data_json
			FROM notification_deliveries d
			JOIN notification_endpoints e ON e.id=d.endpoint_id
			JOIN notifications n ON n.id=d.notification_id
			WHERE d.status IN ('pending', 'retrying') AND d.next_attempt_at <= ? AND e.enabled = 1
			ORDER BY d.next_attempt_at, d.created_at LIMIT 1`, now.Unix())
		if err != nil || r == nil {
			return err
		}
		if _, err := exec(ctx, tx, `UPDATE notification_deliveries SET status='sending', locked_at=?, updated_at=? WHERE id=?`,
			now.Unix(), now.Unix(), r.str("id")); err != nil {
			return err
		}
		d = &delivery{
			id: r.str("id"), notificationID: r.str("notification_id"), endpointID: r.str("endpoint_id"),
			channel: r.str("channel"), endpoint: []byte(r.str("endpoint_json")), attempts: int(r.int("attempt_count")),
			note: notification{id: r.str("notification_id"), appID: r.str("app_id"), title: r.str("title"), body: r.str("body")},
		}
		json.Unmarshal([]byte(r.str("data_json")), &d.note.data)
		return nil
	})
	return d, err
}

func (s *Service) deliver(ctx context.Context, d *delivery) error {
	d.note.appName = "Notification"
	if d.note.appID != "default" {
		d.note.appName = s.displayName(d.note.appID)
	}
	var result deliveryResult
	var err error
	if driver := s.channel(d.channel); driver == nil {
		err = permanent("Unknown notification channel: %s", d.channel)
	} else {
		result, err = driver.deliver(ctx, d.endpoint, d.note)
	}
	if err != nil {
		var p permanentError
		return s.retry(ctx, d, err.Error(), errors.As(err, &p))
	}
	now := time.Now().Unix()
	response := result.response
	if response == nil {
		response = map[string]any{}
	}
	var messageID any
	if result.messageID != "" {
		messageID = result.messageID
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := exec(ctx, tx, `UPDATE notification_deliveries SET status='delivered', attempt_count=attempt_count+1,
				locked_at=NULL, next_attempt_at=NULL, provider_message_id=?, provider_response_json=?,
				last_error=NULL, delivered_at=?, updated_at=? WHERE id=?`,
			messageID, string(marshal(response)), now, now, d.id); err != nil {
			return err
		}
		_, err := exec(ctx, tx, `UPDATE notification_endpoints SET last_success_at=?, updated_at=? WHERE id=?`, now, now, d.endpointID)
		return err
	})
}

// retry 记录失败并安排重试；永久失败时同时停用 endpoint。
func (s *Service) retry(ctx context.Context, d *delivery, message string, forever bool) error {
	now := time.Now()
	attempts := d.attempts + 1
	status, next := "failed", any(nil)
	if !forever && attempts <= len(retryDelays) {
		status, next = "retrying", now.Add(retryDelays[attempts-1]).Unix()
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := exec(ctx, tx, `UPDATE notification_deliveries SET status=?, attempt_count=?, next_attempt_at=?,
				locked_at=NULL, last_error=?, updated_at=? WHERE id=?`,
			status, attempts, next, truncate(message, 2000), now.Unix(), d.id); err != nil {
			return err
		}
		if _, err := exec(ctx, tx, `UPDATE notification_endpoints SET last_failure_at=?, updated_at=? WHERE id=?`,
			now.Unix(), now.Unix(), d.endpointID); err != nil {
			return err
		}
		if forever {
			if _, err := exec(ctx, tx, `UPDATE notification_endpoints SET enabled=0 WHERE id=?`, d.endpointID); err != nil {
				return err
			}
		}
		return nil
	})
}
