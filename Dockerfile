# ビルドは実行機のアーキテクチャで動かし、GOARCH でクロスコンパイルする（手元の amd64 でも QEMU が要らない）。
# Go の版は go.mod の go ディレクティブ以上にする。
FROM --platform=$BUILDPLATFORM golang:1.26.11-bookworm@sha256:ea47ee45f1284d60f9cc09cb2c3bb4f508c256b640bd8bb30342ff13d1adcb52 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/server ./cmd/migrate

# サーバーが既定。migrate の Job は command で /migrate を指定する。
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /out/server /out/migrate /
# runAsNonRoot で確かめられるように数値で指定する
USER 65532:65532
ENTRYPOINT ["/server"]
