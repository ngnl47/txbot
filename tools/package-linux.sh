#!/bin/sh
# 只构建和归档；不连接服务器、不运行负载。
set -eu
if [ "$#" -ne 1 ]; then echo 'usage: package-linux.sh <new-output-directory>' >&2; exit 2; fi
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
out=$1
mkdir "$out"
out=$(CDPATH= cd -- "$out" && pwd)
export GOOS=linux GOARCH=amd64 CGO_ENABLED=0
export GOCACHE=${GOCACHE:-/private/tmp/tx-go-build}
cd "$root"
go build -trimpath -o "$out/txbench" ./cmd/txbench
# 通过 txgame 的公开入口取得诊断服务程序，云端部署沿用自己的资产布局。
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT
python3 "$root/../txgame/cmd/package.py" program --env debug --diagnostics --output "$build/program" >/dev/null
cp "$build/program/server" "$out/server"
cp "$root/tools/cloud_worker.py" "$out/cloud_worker.py"
mkdir "$out/assets"
cp -R "$root/../txgame/server/assets/debug" "$out/assets/debug"
mkdir -p "$out/gen/config"
cp -R "$root/../txgame/server/gen/config/json" "$out/gen/config/json"
python3 - "$out" <<'PY'
import hashlib,json,subprocess,sys
from pathlib import Path
p=Path(sys.argv[1])
files={str(f.relative_to(p)):hashlib.sha256(f.read_bytes()).hexdigest() for f in sorted(p.rglob('*')) if f.is_file()}
(p/'package.json').write_text(json.dumps({'platform':'linux/amd64','goVersion':subprocess.check_output(['go','version'],text=True).strip(),'files':files},indent=2)+'\n')
PY
# 包根固定，部署时再渲染隔离配置。
tar -czf "$out.tar.gz" -C "$out" .
python3 - "$out.tar.gz" <<'PY'
import hashlib,sys
from pathlib import Path
p=Path(sys.argv[1]); digest=hashlib.sha256(p.read_bytes()).hexdigest()
Path(str(p)+'.sha256').write_text(digest+'  '+p.name+'\n');print(digest,p)
PY
