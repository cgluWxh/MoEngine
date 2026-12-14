package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/scrypt"
)

const (
	scryptN, scryptR, scryptP, scryptKeyLen = 1 << 15, 8, 1, 32
)

// HashPassword 生成 scrypt$N$r$p$salt$key 格式的哈希。
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := scrypt.Key([]byte(password), salt, scryptN, scryptR, scryptP, scryptKeyLen)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("scrypt$%d$%d$%d$%s$%s", scryptN, scryptR, scryptP, enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// 旧引擎的密码是 sha256("nodkitSalt"+pw+"233"+pw+"nodkitSalt") 的十六进制，没有每用户的盐。
// 迁移时对它再做一次 scrypt，存成 scrypt-legacy$...：数据库里不再有弱哈希，登录时先按旧规则算出
// SHA-256 再校验，成功后改存普通 scrypt。全部用户都登录过一次后，可以删掉 legacyPrehash 和这个前缀。
const legacyPrefix = "scrypt-legacy$"

func legacyPrehash(password string) string {
	sum := sha256.Sum256([]byte("nodkitSalt" + password + "233" + password + "nodkitSalt"))
	return hex.EncodeToString(sum[:])
}

// WrapLegacyHash 把旧引擎的 SHA-256 十六进制哈希转成 scrypt-legacy 格式（迁移用）。
func WrapLegacyHash(legacyHex string) (string, error) {
	h, err := HashPassword(legacyHex)
	if err != nil {
		return "", err
	}
	return "scrypt-legacy$" + strings.TrimPrefix(h, "scrypt$"), nil
}

// CheckPassword 校验密码。needsUpgrade 表示应改存当前参数的 scrypt。
func CheckPassword(stored, password string) (ok, needsUpgrade bool) {
	if rest, found := strings.CutPrefix(stored, legacyPrefix); found {
		ok, _ := checkScrypt(rest, legacyPrehash(password))
		return ok, true
	}
	if rest, found := strings.CutPrefix(stored, "scrypt$"); found {
		return checkScrypt(rest, password)
	}
	return false, false
}

func checkScrypt(encoded, password string) (ok, outdated bool) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 {
		return false, false
	}
	n, err1 := strconv.Atoi(parts[0])
	r, err2 := strconv.Atoi(parts[1])
	p, err3 := strconv.Atoi(parts[2])
	salt, err4 := base64.RawStdEncoding.DecodeString(parts[3])
	want, err5 := base64.RawStdEncoding.DecodeString(parts[4])
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || n > 1<<20 || r > 32 || p > 16 {
		return false, false
	}
	got, err := scrypt.Key([]byte(password), salt, n, r, p, len(want))
	if err != nil {
		return false, false
	}
	return subtle.ConstantTimeCompare(got, want) == 1, n != scryptN || r != scryptR || p != scryptP
}
