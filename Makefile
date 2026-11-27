.PHONY: contracts check

contracts:
	@go run ./internal/contractgen

check:
	./scripts/check.sh
