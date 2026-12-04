package config

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBattlePublicKeyYAML(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	public := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	path := filepath.Join(t.TempDir(), "battle.yml")
	if err = os.WriteFile(path, []byte("publicKey: |\n  "+strings.ReplaceAll(strings.TrimSpace(public), "\n", "\n  ")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Parse([]string{"--run-mode", "stdio", "--battle-config", path})
	if err != nil || c.BattlePublicKey != public {
		t.Fatal(c.BattlePublicKey, err)
	}
	base := []string{"--scenario", "battle-pair", "--credential", "a", "--peer-credential", "b", "--battle-config", path}
	for _, team := range []string{"1", "2"} {
		c, err := Parse(append(append([]string{}, base...), "--peer-team", team, "--battle-map", "1002"))
		if err != nil || c.BattleMapID != 1002 {
			t.Fatal(c, err)
		}
	}
	for _, extra := range [][]string{{"--peer-team", "0"}, {"--battle-map", "0"}, {"--battle-map", "2147483648"}, {"--peer-credential", "a"}, {"--peer-credential", ""}} {
		if _, err := Parse(append(append([]string{}, base...), extra...)); err == nil {
			t.Fatal("接受无效双玩家参数", extra)
		}
	}
	_ = os.WriteFile(path, []byte("publicKey: invalid\n"), 0600)
	if _, err = Parse([]string{"--run-mode", "stdio", "--battle-config", path}); err == nil {
		t.Fatal("错误公钥未在启动前拒绝")
	}
	if _, err = Parse([]string{"--scenario", "battle", "--credential", "x"}); err == nil {
		t.Fatal("battle 未要求可信公钥")
	}
}
