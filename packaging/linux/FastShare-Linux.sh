#!/bin/sh
# FastShare - Linux başlatıcı.
# Çift tıklayınca açılmazsa terminalde şunu çalıştırın:  sh FastShare-Linux.sh
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "Desteklenmeyen işlemci mimarisi: $(uname -m)"; exit 1 ;;
esac
BIN="$DIR/bin/fastshare-linux-$ARCH"
if [ ! -f "$BIN" ]; then
  echo "Program dosyası bulunamadı: $BIN"; exit 1
fi
# USB bellekler genellikle "çalıştırma izni" olmadan bağlanır; bu durumda
# programı geçici bir klasöre kopyalayıp oradan çalıştırırız.
if [ -x "$BIN" ] && "$BIN" --version >/dev/null 2>&1; then
  exec "$BIN" --portable-dir "$DIR" "$@"
fi
TMP=$(mktemp -d "${TMPDIR:-/tmp}/fastshare.XXXXXX") || exit 1
trap 'rm -rf "$TMP"' EXIT INT TERM
cp "$BIN" "$TMP/fastshare" && chmod +x "$TMP/fastshare" || exit 1
"$TMP/fastshare" --portable-dir "$DIR" "$@"
