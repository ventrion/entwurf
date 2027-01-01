.PHONY: bootstrap doctor build run test lint test-ui screenshot clean

bootstrap doctor build run test lint test-ui screenshot clean:
	@./scripts/dev $@
