package runfile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResultFileRoundTrip(t *testing.T) {
	m := manifest()
	rs := []ShardResult{result(t, m, m.Shards[0], time.Millisecond), result(t, m, m.Shards[1], time.Millisecond)}
	for i := range rs {
		data, err := json.Marshal(rs[i])
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(t.TempDir(), "shard.json")
		if err = os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		var decoded ShardResult
		if err = ReadJSON(p, &decoded); err != nil {
			t.Fatal(err)
		}
		rs[i] = decoded
	}
	s, err := Summarize(m, rs)
	if err != nil || !s.ClientPassed {
		t.Fatalf("%+v %v", s, err)
	}
}
func TestRejectUnknownAndTrailingJSON(t *testing.T) {
	for _, data := range []string{`{"unknown":1}`, `{} {}`} {
		p := filepath.Join(t.TempDir(), "bad.json")
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		var m Manifest
		if err := ReadJSON(p, &m); err == nil {
			t.Fatal("接受无效JSON")
		}
	}
}

func TestAtomicResultFailurePreservesPreviousFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "result.json")
	if err := WriteJSON(p, map[string]int{"complete": 1}); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSON(p, make(chan int)); err == nil {
		t.Fatal("编码失败应返回错误")
	}
	var v map[string]int
	if err := ReadJSON(p, &v); err != nil || v["complete"] != 1 {
		t.Fatalf("%v %v", v, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("临时文件未清理 %v %v", files, err)
	}
}
