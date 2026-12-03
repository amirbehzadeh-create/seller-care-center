.PHONY: up down logs admin user demo demo-refresh test test-integration tidy build build-linux

up:            ## build and start MySQL + app on http://127.0.0.1:8080
	docker compose up -d --build

down:
	docker compose down

logs:
	docker compose logs -f app

admin:         ## create the first admin (asks for a password)
	docker compose exec -it app /app/htcrm user create -u admin -r admin -n "ادمین"

user:          ## make user U=name R=agent|supervisor|admin N="نام"
	docker compose exec -it app /app/htcrm user create -u $(U) -r $(R) -n "$(N)"

demo:          ## register the demo source and three sample scenarios
	docker compose exec app /app/htcrm demo-setup

demo-refresh:  ## regenerate fake demo data relative to today
	docker compose exec -T mysql mysql -uroot -proot_local < deploy/mysql-init/02_demo_data.sql
	docker compose exec -T mysql mysql -uroot -proot_local < deploy/mysql-init/03_demo_contacts.sql

test-integration: ## unit + MySQL integration tests inside Docker
	docker compose --profile test run --rm tester

tidy:          ## write go.sum using a Go container (commit the result)
	docker run --rm -v "$(PWD)":/src -w /src golang:1.24-alpine go mod tidy

test:          ## unit tests (needs Go 1.24 locally)
	go test ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/htcrm ./cmd/htcrm

build-linux:   ## static binary for a Linux amd64 server
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/htcrm-linux-amd64 ./cmd/htcrm
