package notify

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// handlerPaths：(App, 旧 handler 名) → 新 inbound path。App 在 moe.yaml 里声明同样的 path。
var handlerPaths = map[[2]string]string{
	{"notekit", "rpost"}:    "/api/inbound/rpost",
	{"notekit", "rpost_ai"}: "/api/inbound/rpost-ai",
}

const migratedHistory = 14 * 24 * time.Hour

// Migrate 把旧引擎 engine.db 里的通知数据导入通知数据库（只能导入到空库），返回各表的行数。
//
// 导入渠道 endpoint、通知偏好、快速通知 URL、inbound 路由、14 天内的通知和投递记录。
// 旧路由的 handler 名换成 handlerPaths 里的 path，没有对应关系的不导入。
// 旧库中未完成的投递标成 skipped，不会在新系统里补发。
func Migrate(ctx context.Context, enginePath, targetPath string) (map[string]int, error) {
	absolute, err := filepath.Abs(enginePath)
	if err != nil {
		return nil, err
	}
	source, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: absolute}).String()+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer source.Close()
	db, err := openDB(targetPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	target := &Service{db: db}

	counts := map[string]int{}
	err = target.tx(ctx, func(out *sql.Tx) error {
		existing, err := queryOne(ctx, out, `SELECT count(*) AS n FROM notification_endpoints`)
		if err != nil {
			return err
		}
		if existing.int("n") > 0 {
			return errors.New("the notification database already has endpoints; refusing to migrate twice")
		}
		// copyRows 只复制新表里有的列。
		copyRows := func(table string, rows []row) error {
			info, err := query(ctx, out, `SELECT name FROM pragma_table_info(?)`, table)
			if err != nil {
				return err
			}
			columns := make([]string, len(info))
			for i, c := range info {
				columns[i] = c.str("name")
			}
			stmt := fmt.Sprintf("INSERT INTO %s(%s) VALUES (%s)", table, strings.Join(columns, ","),
				strings.TrimSuffix(strings.Repeat("?,", len(columns)), ","))
			for _, r := range rows {
				values := make([]any, len(columns))
				for i, column := range columns {
					value, ok := r[column]
					if !ok {
						return fmt.Errorf("%s: column %s is missing in the old database", table, column)
					}
					values[i] = value
				}
				if _, err := exec(ctx, out, stmt, values...); err != nil {
					return fmt.Errorf("%s: %w", table, err)
				}
			}
			counts[table] = len(rows)
			return nil
		}
		load := func(table, stmt string, args ...any) error {
			rows, err := query(ctx, source, stmt, args...)
			if err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
			return copyRows(table, rows)
		}

		for _, table := range []string{"notification_endpoints", "notification_endpoint_preferences", "notification_quick_endpoints"} {
			if err := load(table, "SELECT * FROM "+table); err != nil {
				return err
			}
		}
		all, err := query(ctx, source, `SELECT * FROM inbound_routes`)
		if err != nil {
			return err
		}
		routes := []row{}
		for _, r := range all {
			if path, ok := handlerPaths[[2]string{r.str("target_app_id"), r.str("handler_name")}]; ok {
				r["handler_name"] = path
				routes = append(routes, r)
			}
		}
		if err := copyRows("inbound_routes", routes); err != nil {
			return err
		}
		counts["inbound_routes_dropped"] = len(all) - len(routes)

		since := time.Now().Add(-migratedHistory).Unix()
		if err := load("notifications", `SELECT * FROM notifications WHERE created_at >= ?`, since); err != nil {
			return err
		}
		if err := load("notification_deliveries", `SELECT d.* FROM notification_deliveries d
			JOIN notifications n ON n.id = d.notification_id WHERE n.created_at >= ?`, since); err != nil {
			return err
		}
		skipped, err := exec(ctx, out, `UPDATE notification_deliveries SET status='skipped', locked_at=NULL, next_attempt_at=NULL,
			last_error=COALESCE(last_error, 'not delivered before migration')
			WHERE status IN ('pending', 'sending', 'retrying')`)
		counts["deliveries_skipped"] = int(skipped)
		return err
	})
	return counts, err
}
