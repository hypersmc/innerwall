# Control-plane image: build the SPA, embed it into a static Go binary, ship
# the binary alone. One artifact, no runtime beyond the binary (ADR-0008).

FROM node:22-alpine AS ui
WORKDIR /src/ui
COPY ui/package.json ui/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY ui/ ./
# The build generates the console's API types from the operator surface's
# contract, which lives outside ui/.
COPY api/openapi.yaml ../api/openapi.yaml
RUN npm run build

# The Go base is pinned to the patch release go.mod requires, so the image
# never builds with an older, unpatched toolchain.
FROM golang:1.26.12-alpine AS build
# git lets the toolchain stamp the binary with the commit it was built from
# (vcs.revision), which the control plane reports as its version.
RUN apk add --no-cache git
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/ui/dist ./ui/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/nolateral ./cmd/nolateral
RUN mkdir -p /out/state

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/nolateral /nolateral
# State directory (signing authority) owned by the runtime user; a volume
# mounted here inherits the ownership on first use.
COPY --from=build --chown=nonroot:nonroot /out/state /var/lib/nolateral
EXPOSE 8080 8443
ENTRYPOINT ["/nolateral"]
