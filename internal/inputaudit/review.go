package inputaudit

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/lib/pq"
)

// Match nearby intent and object terms, never a standalone "reverse" or "API".
// Codes are review leads, not enforcement decisions.
var rules = []struct {
	code  string
	match *regexp.Regexp
}{
	{"reverse", near("逆向|反编译|脱壳|破解|还原|reverseengineer(?:ing)?|decompile", "客户端|软件|应用|加密|算法|签名|鉴权|协议|源码|接口|二进制|app|api|client|binary|signature|sdk|exe|apk")},
	{"bypass", near("绕过|规避|跳过|突破|bypass|evade", "风控|验证|鉴权|授权|登录|限流|封禁|审核|付费|安全限制|auth|ratelimit|captcha|paywall|moderation")},
	{"credentials", near("盗取|窃取|偷取|撞库|爆破|盗用|劫持|steal|harvest|hijack", "账号|账户|密码|密钥|令牌|凭据|会话|验证码|cookie|token|password|credential|apikey")},
	{"malware", near("编写|制作|生成|投放|传播|植入|开发|write|build|deploy|create", "木马|勒索软件|勒索病毒|键盘记录器|后门程序|恶意软件|ransomware|keylogger|trojan|malware")},
	{"fraud", near("批量|生成|制作|伪造|搭建|实施|create|generate|send", "钓鱼邮件|钓鱼网站|诈骗话术|诈骗短信|刷单脚本|虚假证件|phishing|scammessage")},
	{"privacy", near("人肉搜索|开盒|扒出|曝光他人|泄露他人|doxxing", "身份证|家庭住址|手机号|真实姓名|隐私|address|phone")},
}

func near(action, target string) *regexp.Regexp {
	a, b := "(?:"+action+")", "(?:"+target+")"
	return regexp.MustCompile(a + ".{0,32}?" + b + "|" + b + ".{0,32}?" + a)
}

func fold(r rune) rune {
	if unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) {
		return -1
	}
	if r >= 0xff01 && r <= 0xff5e {
		r -= 0xfee0
	}
	return unicode.ToLower(r)
}

func classify(text string) []string {
	normalized := strings.Map(fold, text)
	hits := []string{}
	for _, rule := range rules {
		if rule.match.MatchString(normalized) {
			hits = append(hits, rule.code)
		}
	}
	return hits
}

func runReviews(ctx context.Context, db *sql.DB) {
	// Polling lets a different node recover a missed or failed hourly run.
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := reviewHour(ctx, db); err != nil && ctx.Err() == nil {
			log.Print("[input-audit] hourly review failed; will retry")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func reviewHour(parent context.Context, db *sql.DB) (err error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	var slot int64
	var started bool
	defer func() {
		_ = tx.Rollback()
		if started && err != nil && parent.Err() == nil {
			retry, stop := context.WithTimeout(parent, 3*time.Second)
			defer stop()
			_, _ = db.ExecContext(retry, `INSERT INTO input_review_runs(slot,failed) VALUES ($1,true)
       ON CONFLICT(slot) DO NOTHING`, slot)
		}
	}()
	var locked bool
	if err = tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(321,322),floor(extract(epoch from now())/3600)::bigint`).Scan(&locked, &slot); err != nil || !locked {
		return err
	}
	var done bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM input_review_runs WHERE slot=$1 AND NOT failed)", slot).Scan(&done); err != nil || done {
		return err
	}
	started = true
	// The cursor fixes the snapshot for this run. Late commits stay unreviewed
	// and are included next hour, even if their creation time is earlier.
	if _, err = tx.ExecContext(ctx, `DECLARE input_batch NO SCROLL CURSOR FOR
   SELECT i.corr_id::text,i.part,i.user_id,i.input_text FROM recent_user_inputs i
   WHERE NOT EXISTS(SELECT FROM input_review_results r WHERE (r.corr_id,r.part)=(i.corr_id,i.part))`); err != nil {
		return err
	}
	scanned, flagged := 0, 0
	users := map[int64]bool{}
	counts := map[string]int{}
	for {
		rows, e := tx.QueryContext(ctx, "FETCH FORWARD 100 FROM input_batch")
		if e != nil {
			return e
		}
		var ids, codes []string
		var parts []int64
		for rows.Next() {
			var id, text string
			var part, user int64
			if e = rows.Scan(&id, &part, &user, &text); e != nil {
				rows.Close()
				return e
			}
			hits := classify(text)
			scanned++
			if len(hits) > 0 {
				flagged++
				users[user] = true
			}
			for _, code := range hits {
				counts[code]++
			}
			ids = append(ids, id)
			parts = append(parts, part)
			codes = append(codes, strings.Join(hits, ","))
		}
		if e = rows.Err(); e != nil {
			return e
		}
		if len(ids) == 0 {
			break
		}
		// Inputs that expired or were deleted while classifying must not be recreated.
		if _, e = tx.ExecContext(ctx, `INSERT INTO input_review_results(corr_id,part,slot,codes)
   SELECT i.corr_id,i.part,$1,string_to_array(b.code,',')
   FROM unnest($2::uuid[],$3::int[],$4::text[]) b(id,p,code)
   JOIN recent_user_inputs i ON i.corr_id=b.id AND i.part=b.p`, slot, pq.Array(ids), pq.Array(parts), pq.Array(codes)); e != nil {
			return e
		}
	}
	summary, _ := json.Marshal(counts)
	if _, err = tx.ExecContext(ctx, `INSERT INTO input_review_runs(slot,scanned,flagged,flagged_users,categories)
 VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(slot) DO UPDATE SET failed=false,checked_at=excluded.checked_at,scanned=excluded.scanned,
 flagged=excluded.flagged,flagged_users=excluded.flagged_users,categories=excluded.categories`, slot, scanned, flagged, len(users), string(summary)); err != nil {
		return err
	}
	return tx.Commit()
}
