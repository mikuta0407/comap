# build
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /comap .

# run
FROM alpine:3.21
# 地図PDFを画像にする pdftoppm
RUN apk add --no-cache poppler-utils
COPY --from=build /comap /usr/local/bin/comap
EXPOSE 8080
ENTRYPOINT ["comap", "-addr", ":8080", "-data", "/data", "-images", "/images"]
