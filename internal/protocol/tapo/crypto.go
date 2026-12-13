package tapo

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ghoti-cat/owl/internal/cryptoutil"
)

// verifyDeviceConfirm checks the camera's challenge device_confirm value against
// the expected SHA-256(cnonce + passwordHash + nonce) + nonce + cnonce proof.
func verifyDeviceConfirm(deviceConfirm, cnonce, nonce, passwordHash string) (hashedKey string, ok bool) {
	hashedKey = cryptoutil.SHA256UpperHex(cnonce + passwordHash + nonce)
	expectedFull := hashedKey + nonce + cnonce
	if subtle.ConstantTimeCompare([]byte(deviceConfirm), []byte(expectedFull)) == 1 {
		return hashedKey, true
	}
	if subtle.ConstantTimeCompare([]byte(deviceConfirm), []byte(hashedKey)) == 1 {
		return hashedKey, true
	}
	return "", false
}

// computeDigestPassword returns the Tapo Auth V3 login step-2 digest_passwd.
func computeDigestPassword(passwordHash, cnonce, nonce string) string {
	return cryptoutil.SHA256UpperHex(passwordHash+cnonce+nonce) + cnonce + nonce
}

// deriveSessionKeys derives the 16-byte AES-128-CBC key (lsk) and IV (ivb).
func deriveSessionKeys(cnonce, nonce, hashedKey string) (lsk, ivb []byte) {
	lskSum := sha256.Sum256([]byte("lsk" + cnonce + nonce + hashedKey))
	ivbSum := sha256.Sum256([]byte("ivb" + cnonce + nonce + hashedKey))
	return lskSum[:16], ivbSum[:16]
}

// computeTapoTag computes the Tapo_tag request header signature for an encrypted request.
func computeTapoTag(passwordHash, cnonce, requestBody string, seq int) string {
	tagKey := cryptoutil.SHA256UpperHex(passwordHash + cnonce)
	return cryptoutil.SHA256UpperHex(tagKey + requestBody + strconv.Itoa(seq))
}

func encryptAES128CBC(plaintext, key, iv []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("create aes cipher: %w", err)
	}
	if len(iv) != aes.BlockSize {
		return "", fmt.Errorf("invalid iv length: %d", len(iv))
	}

	padded := pkcs7Pad(plaintext, aes.BlockSize)
	ciphertext := make([]byte, len(padded))
	mode := cipher.NewCBCEncrypter(block, iv)
	mode.CryptBlocks(ciphertext, padded)
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

func decryptAES128CBC(b64Ciphertext string, key, iv []byte) ([]byte, error) {
	ciphertext, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64Ciphertext))
	if err != nil {
		return nil, fmt.Errorf("decode base64 ciphertext: %w", err)
	}
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("invalid ciphertext length: %d", len(ciphertext))
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create aes cipher: %w", err)
	}
	if len(iv) != aes.BlockSize {
		return nil, fmt.Errorf("invalid iv length: %d", len(iv))
	}

	plaintext := make([]byte, len(ciphertext))
	mode := cipher.NewCBCDecrypter(block, iv)
	mode.CryptBlocks(plaintext, ciphertext)
	return pkcs7Unpad(plaintext, aes.BlockSize)
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	padLen := blockSize - (len(data) % blockSize)
	padding := bytes.Repeat([]byte{byte(padLen)}, padLen)
	out := make([]byte, len(data)+padLen)
	copy(out, data)
	copy(out[len(data):], padding)
	return out
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, errors.New("invalid pkcs7 padded length")
	}
	padLen := int(data[len(data)-1])
	if padLen == 0 || padLen > blockSize || padLen > len(data) {
		return nil, errors.New("invalid pkcs7 padding byte")
	}
	for _, b := range data[len(data)-padLen:] {
		if int(b) != padLen {
			return nil, errors.New("corrupt pkcs7 padding")
		}
	}
	return data[:len(data)-padLen], nil
}
