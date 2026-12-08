#!/usr/bin/env bash
# Compila o madeploy para o SO/arquitetura do destino e instala.
#   scripts/install.sh --local [--prefix=DIR]
#   scripts/install.sh --ssh --user=USUARIO --server=HOST [--port=22] [--prefix=DIR] [--sudo]
set -euo pipefail

usage() {
	cat <<'EOF'
Uso:
  install.sh --local [--prefix=DIR]
  install.sh --ssh --user=USUARIO --server=HOST [--port=N] [--prefix=DIR] [--sudo]

  --local         instala nesta máquina (padrão: $(go env GOPATH)/bin)
  --ssh           instala numa máquina remota (padrão: ~/.local/bin do usuário remoto)
  --user=U        usuário SSH remoto
  --server=H      host ou IP remoto (também aceita um alias do ~/.ssh/config)
  --port=N        porta SSH (padrão 22)
  --prefix=DIR    diretório de instalação
  --sudo          usa sudo no remoto (ex.: --prefix=/usr/local/bin)
EOF
}

die() { echo "erro: $*" >&2; exit 1; }

mode="" user="" server="" port=22 prefix="" sudo=""
for arg in "$@"; do
	case "$arg" in
		--local)    mode=local ;;
		--ssh)      mode=ssh ;;
		--user=*)   user="${arg#*=}" ;;
		--server=*) server="${arg#*=}" ;;
		--port=*)   port="${arg#*=}" ;;
		--prefix=*) prefix="${arg#*=}" ;;
		--sudo)     sudo="sudo " ;;
		-h|--help)  usage; exit 0 ;;
		*)          usage >&2; die "opção desconhecida: $arg" ;;
	esac
done
[ -n "$mode" ] || { usage >&2; die "escolha --local ou --ssh"; }
[[ "$port" =~ ^[0-9]+$ ]] || die "--port inválida: $port"
command -v go >/dev/null || die "go não encontrado no PATH"

cd "$(dirname "$0")/.."
version="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"

goos() {
	case "$1" in
		Linux)  echo linux ;;
		Darwin) echo darwin ;;
		*) die "sistema não suportado: $1" ;;
	esac
}

goarch() {
	case "$1" in
		x86_64|amd64)  echo amd64 ;;
		aarch64|arm64) echo arm64 ;;
		armv7l|armv6l) echo arm ;;
		*) die "arquitetura não suportada: $1" ;;
	esac
}

build() { # build OS ARCH SAÍDA
	echo "→ compilando madeploy $version para $1/$2"
	CGO_ENABLED=0 GOOS="$1" GOARCH="$2" go build -trimpath \
		-ldflags "-s -w -X main.version=$version" -o "$3" ./cmd/madeploy
}

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

if [ "$mode" = local ]; then
	prefix="${prefix:-$(go env GOPATH)/bin}"
	build "$(goos "$(uname -s)")" "$(goarch "$(uname -m)")" "$tmp/madeploy"
	mkdir -p "$prefix"
	install -m 755 "$tmp/madeploy" "$prefix/madeploy"
	"$prefix/madeploy" --version
	echo "✓ instalado em $prefix/madeploy"
	case ":$PATH:" in *":$prefix:"*) ;; *) echo "! $prefix não está no PATH" ;; esac
	exit 0
fi

[ -n "$user" ] || die "--ssh exige --user=USUARIO"
[ -n "$server" ] || die "--ssh exige --server=HOST"
target="$user@$server"

echo "→ detectando o sistema de $target"
uname_out="$(ssh -p "$port" "$target" 'uname -sm')" || die "falha ao conectar em $target"
read -r ros rarch <<<"$uname_out"
build "$(goos "$ros")" "$(goarch "$rarch")" "$tmp/madeploy"

remote_tmp="/tmp/madeploy.$$"
echo "→ copiando para $target"
scp -P "$port" -q "$tmp/madeploy" "$target:$remote_tmp"

# Prefixo entre aspas simples (escapado); sem prefixo, $HOME é expandido no remoto.
if [ -n "$prefix" ]; then
	dest="'${prefix//\'/\'\\\'\'}'"
else
	dest='"$HOME/.local/bin"'
fi
ssh -t -p "$port" "$target" \
	"${sudo}mkdir -p $dest && ${sudo}install -m 755 $remote_tmp $dest/madeploy && rm -f $remote_tmp && $dest/madeploy --version"
echo "✓ instalado em $target:${prefix:-~/.local/bin}/madeploy"
[ -n "$prefix" ] || echo "  se 'madeploy' não for encontrado lá: echo 'export PATH=\"\$HOME/.local/bin:\$PATH\"' >> ~/.bashrc"
