.PHONY: bootstrap doctor build status run test lint test-ui screenshot clean

bootstrap doctor build status run test lint test-ui screenshot clean:
	@./scripts/dev $@
