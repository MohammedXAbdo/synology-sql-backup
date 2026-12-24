.PHONY: test build spk verify clean

test:
	go test -v -race ./...

build:
	CGO_ENABLED=0 go build -o build/synosqlbackup ./cmd/synosqlbackup

spk:
	./scripts/build-spk.sh

verify:
	./scripts/verify-spk.sh

clean:
	rm -rf build dist
