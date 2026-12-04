package config

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"gopkg.in/yaml.v3"
	"os"
)

// loadBattleKey 只接收可信部署配置，不读取大厅响应提供的密钥。
func loadBattleKey(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var config struct {
		PublicKey string `yaml:"publicKey"`
	}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if err = d.Decode(&config); err != nil {
		return "", err
	}
	block, _ := pem.Decode([]byte(config.PublicKey))
	if block == nil {
		return "", fmt.Errorf("battle publicKey 需要 PEM RSA 公钥")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("battle publicKey: %w", err)
	}
	if _, ok := key.(*rsa.PublicKey); !ok {
		return "", fmt.Errorf("battle publicKey 需要 RSA 公钥")
	}
	return config.PublicKey, nil
}
