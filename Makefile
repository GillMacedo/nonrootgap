.PHONY: test lint demo

test:
	test -z "$$(gofmt -l plugin tests)"
	go vet ./...
	go test -race ./...

lint:
	claude plugin validate ./plugin --strict
	claude plugin validate . --strict

# Exit 1 means it found problems, which broken.yaml has on purpose.
demo:
	go run ./plugin/scripts --dockerfile ghcr.io/example/payments-api=examples/payments/api.Dockerfile --dockerfile ghcr.io/example/payments-worker=examples/payments/worker.Dockerfile --image-user ghcr.io/example/metrics-proxy=65534 examples/payments/broken.yaml || test $$? -eq 1
	go run ./plugin/scripts --dockerfile ghcr.io/example/payments-api=examples/payments/api.fixed.Dockerfile --dockerfile ghcr.io/example/payments-worker=examples/payments/worker.Dockerfile --image-user ghcr.io/example/metrics-proxy=65534 examples/payments/fixed.yaml
	go run ./plugin/scripts --dockerfile ghcr.io/su541/cert-manager-desec-webhook=tests/testdata/real/desec/Dockerfile tests/testdata/real/desec/rendered.yaml || test $$? -eq 1
