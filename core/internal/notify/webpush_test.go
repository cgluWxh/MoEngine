package notify

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// RFC 8291 附录 A 的测试向量。
const (
	testSenderPrivate  = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
	testReceiverPublic = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	testAuth           = "BTBZMqHH6r4Tts7J_aSIgg"
	testSalt           = "DGv6ra1nlYgDCS1FRnbzlw"
	testEncrypted      = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
)

func TestEncryptMatchesRFC8291(t *testing.T) {
	sender := must(ecdh.P256().NewPrivateKey(must(decodeBase64(testSenderPrivate))))
	body, err := encryptPushWith([]byte("When I grow up, I want to be a watermelon"), testReceiverPublic, testAuth, sender, must(decodeBase64(testSalt)))
	if err != nil {
		t.Fatal(err)
	}
	if got := base64.RawURLEncoding.EncodeToString(body); got != testEncrypted {
		t.Fatalf("encrypted: %s", got)
	}
}

// FCM 走代理时 VAPID 的 aud 仍是 Google 的域名，签名能用公钥验证。
func TestWebPushThroughProxy(t *testing.T) {
	var got *http.Request
	var size int
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got, size = r, len(body)
		w.WriteHeader(http.StatusCreated)
	}))
	defer proxy.Close()
	s, _ := newService(t, Config{VAPIDPrivate: testSenderPrivate, VAPIDSubject: "mailto:a@example.com", FCMProxy: proxy.URL + "/any/fcm"}, false)
	endpoint := `{"endpoint":"https://fcm.googleapis.com/fcm/send/xyz","keys":{"p256dh":"` + testReceiverPublic + `","auth":"` + testAuth + `"}}`
	result, err := s.channel("webpush").deliver(ctx, []byte(endpoint), notification{id: "mn_1", appID: "default", body: "b"})
	if err != nil || result.response["status_code"] != 201 || size == 0 {
		t.Fatal(err, result)
	}
	if got.URL.Path != "/any/fcm/fcm/send/xyz" || got.Header.Get("Content-Encoding") != "aes128gcm" || got.Header.Get("TTL") != "86400" {
		t.Fatalf("request: %s %v", got.URL.Path, got.Header)
	}
	token, public, _ := strings.Cut(strings.TrimPrefix(got.Header.Get("Authorization"), "vapid t="), ",k=")
	parts := strings.Split(token, ".")
	var claims map[string]any
	json.Unmarshal(must(decodeBase64(parts[1])), &claims)
	if claims["aud"] != "https://fcm.googleapis.com" || claims["sub"] != "mailto:a@example.com" {
		t.Fatalf("claims: %v", claims)
	}
	key := must(parseVAPIDKey(testSenderPrivate))
	if want := base64.RawURLEncoding.EncodeToString(must(key.PublicKey.Bytes())); public != want {
		t.Fatalf("public key: %s", public)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	signature := must(decodeBase64(parts[2]))
	if !ecdsa.Verify(&key.PublicKey, sum[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
		t.Fatal("bad signature")
	}
}
