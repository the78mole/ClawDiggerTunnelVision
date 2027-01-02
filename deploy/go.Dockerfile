# @relation(DEL-004, scope=file)
# One small image for each program in Go: docker build -f deploy/go.Dockerfile --build-arg PROGRAM=clawdigger-webhook .
# It holds the program and the certificates, no shell and nothing else. Only the coordinator needs git as well, and the API
# the files of Swagger UI: docker build -f deploy/go.Dockerfile --target coordinator . (or: --target api)

FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
WORKDIR /source
COPY go.mod go.su[m] ./
RUN go mod download
COPY cmd cmd
COPY internal internal
ARG PROGRAM=clawdigger-coordinator CLAWDIGGER_VERSION=0.0.0 TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -o /out/program \
        -ldflags="-s -w -X github.com/the78mole/ClawDiggerTunnelVision/internal/version.Number=${CLAWDIGGER_VERSION}" \
        "./cmd/${PROGRAM:?}" \
    && mkdir -p /out/folders/wake /out/folders/run/broker /out/folders/run/desk/web /out/folders/run/desk/api /out/folders/run/desk/broker \
    && cd /out && mkdir -p of-coordinator/data of-coordinator/mirrors of-coordinator/lists of-coordinator/wake \
        of-coordinator/run/desk/web of-coordinator/run/desk/api of-coordinator/run/desk/broker

FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2 AS coordinator
RUN apk add --no-cache ca-certificates git tzdata
COPY --from=build --chown=10001:10001 /out/of-coordinator/ /
COPY --from=build /out/program /program
ENV HOME=/tmp
USER 10001:10001
ENTRYPOINT ["/program"]

FROM --platform=$BUILDPLATFORM node:26-trixie-slim@sha256:a74d637856659a6f5bb7e8e815a0c9c0be1901711ae0d0279c1e8a53e8d0c27e AS node
WORKDIR /opt/swagger-ui
COPY deploy/swagger-ui/package.json deploy/swagger-ui/package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund

FROM scratch AS program
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
# A new volume takes over the owner of the folder in the image.
COPY --from=build --chown=10001:10001 /out/folders/ /
COPY --from=build /out/program /program
USER 10001:10001
ENTRYPOINT ["/program"]

FROM program AS api
COPY --from=node /opt/swagger-ui/node_modules/swagger-ui-dist/swagger-ui.css \
    /opt/swagger-ui/node_modules/swagger-ui-dist/swagger-ui-bundle.js \
    /opt/swagger-ui/node_modules/swagger-ui-dist/swagger-ui-bundle.js.LICENSE.txt \
    /opt/swagger-ui/node_modules/swagger-ui-dist/LICENSE \
    /opt/swagger-ui/node_modules/swagger-ui-dist/NOTICE /opt/swagger-ui/

# What is built without --target.
FROM program
