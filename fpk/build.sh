#!/usr/bin/env bash
# go-mon 飞牛 fpk 打包脚本：组装包目录（含内置 hub 镜像）并调用 fnpack 出包。
# 用法：make fpk  或  bash fpk/build.sh
# 前置：go-mon-hub:latest 镜像已构建（make docker-hub / make image）
# 产物：fpk/dist/gomon-<version>-x86.fpk（需本机安装 fnpack：pip install fnpack 或官方渠道）

set -euo pipefail

FPK_DIR="$(cd "$(dirname "$0")" && pwd)"
DIST="$FPK_DIR/dist"
APPNAME="gomon"

# 版本取 git describe（v0.4.0-136-gxxx → 0.4.0；fpk version 格式 x[.y[.z]]）
VERSION="$(git -C "$FPK_DIR/.." describe --tags --always 2>/dev/null | sed 's/^v//;s/-[0-9]*-g.*$//' )"
VERSION="${VERSION:-0.4.0}"
echo "== go-mon fpk 打包：version=$VERSION"

# 0) 确认 hub 镜像
if ! docker image inspect go-mon-hub:latest >/dev/null 2>&1; then
  echo "错误：本地无 go-mon-hub:latest 镜像，请先执行 make docker-hub 或 make image" >&2
  exit 1
fi

# 1) 组装暂存包目录（manifest 版本注入）
rm -rf "$DIST/package"
mkdir -p "$DIST/package"
cp -r "$FPK_DIR"/{manifest,config,app,cmd,wizard,LICENSE,ICON.PNG,ICON_256.PNG} "$DIST/package/"
sed -i "s/^version = .*/version = $VERSION/" "$DIST/package/manifest"

# 2) 内置 hub 镜像（docker save 压缩，安装时 install_init docker load）
mkdir -p "$DIST/package/app/images"
echo "== 导出 go-mon-hub:latest …"
docker save go-mon-hub:latest | gzip > "$DIST/package/app/images/go-mon-hub.tar.gz"
ls -lh "$DIST/package/app/images/go-mon-hub.tar.gz"

# 3) fnpack 出包（未安装则保留暂存目录供手动处理）
if command -v fnpack >/dev/null 2>&1; then
  (cd "$DIST/package" && fnpack build --nosign)
  echo "== 产物："
  ls -lh "$DIST/package"/*.fpk
else
  echo "== 未安装 fnpack：包目录已就绪 $DIST/package"
  echo "   安装 fnpack 后执行：cd $DIST/package && fnpack build --nosign"
fi
