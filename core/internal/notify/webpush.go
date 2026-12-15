package notify

// Web Push：消息加密按 RFC 8291（aes128gcm），发送方身份按 RFC 8292（VAPID）。

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type webPush struct{ service *Service }

func (c *webPush) name() string           { return "webpush" }
func (c *webPush) capabilities() []string { return []string{"outbound"} }

type subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

const fcmOrigin = "https://fcm.googleapis.com"

func (c *webPush) deliver(ctx context.Context, endpoint []byte, n notification) (deliveryResult, error) {
	cfg := c.service.config
	if cfg.VAPIDPrivate == "" {
		return deliveryResult{}, permanent("vapid_private is not configured")
	}
	var sub subscription
	if err := json.Unmarshal(endpoint, &sub); err != nil || sub.Endpoint == "" {
		return deliveryResult{}, permanent("invalid Web Push subscription")
	}
	payload := maps.Clone(n.data)
	if payload == nil {
		payload = map[string]any{}
	}
	payload["notificationId"] = n.id
	payload["appId"] = n.appID
	payload["title"] = requiredTitle(n)
	payload["body"] = n.body

	key, err := parseVAPIDKey(cfg.VAPIDPrivate)
	if err != nil {
		return deliveryResult{}, fmt.Errorf("vapid_private: %w", err)
	}
	// 有些服务器连不上 Google 的推送域名，发送时换成配置的反向代理；
	// 保存的订阅不变，VAPID 的 aud 仍然是原始域名。
	target := sub.Endpoint
	authorization, err := vapidHeader(key, sub.Endpoint, cfg.VAPIDSubject, time.Now())
	if err != nil {
		return deliveryResult{}, err
	}
	if rest, ok := strings.CutPrefix(target, fcmOrigin); ok {
		target = cfg.FCMProxy + rest
	}
	body, err := encryptPush(marshal(payload), sub.Keys.P256dh, sub.Keys.Auth)
	if err != nil {
		return deliveryResult{}, fmt.Errorf("encrypt Web Push message: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return deliveryResult{}, permanent("invalid Web Push endpoint URL")
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", "86400")
	req.Header.Set("Urgency", "high")
	res, err := c.service.client.Do(req)
	if err != nil {
		return deliveryResult{}, withoutURL(err)
	}
	defer res.Body.Close()
	detail, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return deliveryResult{}, permanent("Web Push subscription expired (%d)", res.StatusCode)
	case res.StatusCode > http.StatusAccepted:
		return deliveryResult{}, fmt.Errorf("Web Push failed: %w", httpError{res.StatusCode, detail})
	}
	return deliveryResult{response: map[string]any{"status_code": res.StatusCode}}, nil
}

// decodeBase64 接受 base64url 或标准 base64，带不带填充都行。
func decodeBase64(s string) ([]byte, error) {
	s = strings.NewReplacer("+", "-", "/", "_", "\n", "", "\r", "", " ", "").Replace(s)
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

// parseVAPIDKey 接受 32 字节的原始私钥、DER（SEC1 / PKCS#8）的 base64，或 PEM。
func parseVAPIDKey(value string) (*ecdsa.PrivateKey, error) {
	var der []byte
	if block, _ := pem.Decode([]byte(value)); block != nil {
		der = block.Bytes
	} else {
		decoded, err := decodeBase64(value)
		if err != nil {
			return nil, errors.New("not a base64 key")
		}
		if len(decoded) == 32 {
			return ecdsa.ParseRawPrivateKey(elliptic.P256(), decoded)
		}
		der = decoded
	}
	if key, err := x509.ParseECPrivateKey(der); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if key, ok := parsed.(*ecdsa.PrivateKey); err == nil && ok {
		return key, nil
	}
	return nil, errors.New("not a P-256 private key")
}

func vapidHeader(key *ecdsa.PrivateKey, endpoint, subject string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return "", permanent("invalid Web Push endpoint URL")
	}
	public, err := key.PublicKey.Bytes()
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	signed := encode([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + encode(marshal(map[string]any{
		"aud": u.Scheme + "://" + u.Host, "exp": now.Add(12 * time.Hour).Unix(), "sub": subject,
	}))
	sum := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", err
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return "vapid t=" + signed + "." + encode(signature) + ",k=" + encode(public), nil
}

const pushRecordSize = 4096

// encryptPush 把消息加密给订阅的浏览器，返回 aes128gcm 请求体。
func encryptPush(plaintext []byte, p256dh, auth string) ([]byte, error) {
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	return encryptPushWith(plaintext, p256dh, auth, sender, salt)
}

func encryptPushWith(plaintext []byte, p256dh, auth string, sender *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	receiverBytes, err := decodeBase64(p256dh)
	if err != nil {
		return nil, fmt.Errorf("p256dh: %w", err)
	}
	receiver, err := ecdh.P256().NewPublicKey(receiverBytes)
	if err != nil {
		return nil, fmt.Errorf("p256dh: %w", err)
	}
	secret, err := decodeBase64(auth)
	if err != nil || len(secret) == 0 {
		return nil, errors.New("invalid auth secret")
	}
	shared, err := sender.ECDH(receiver)
	if err != nil {
		return nil, err
	}
	senderBytes := sender.PublicKey().Bytes()
	info := "WebPush: info\x00" + string(receiverBytes) + string(senderBytes)
	ikm, err := hkdf.Key(sha256.New, shared, secret, info, 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// 只用一条记录：明文后跟结束标记 0x02。推送服务限制请求体不超过 4096 字节。
	header := len(salt) + 4 + 1 + len(senderBytes)
	if header+len(plaintext)+1+gcm.Overhead() > pushRecordSize {
		return nil, errPushTooLarge
	}
	out := append([]byte{}, salt...)
	out = binary.BigEndian.AppendUint32(out, pushRecordSize)
	out = append(out, byte(len(senderBytes)))
	out = append(out, senderBytes...)
	return gcm.Seal(out, nonce, append(append([]byte{}, plaintext...), 2), nil), nil
}

var errPushTooLarge = errors.New("message is too large for Web Push")
