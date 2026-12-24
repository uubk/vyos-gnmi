.PHONY: test lint build definitions generate lab-test

# The VyOS build the schema describes: the version of the image, and the
# commit of vyos-1x that image was built from.
VYOS_VERSION := 2026.11.26-0016-rolling
VYOS_1X_COMMIT := f0610eafbe113c65256693bb5e08e171756c49ea
VYOS_1X := .cache/vyos-1x
# The modules of operational state, one per area of the state package.
STATE_MODULES := vyos-interfaces-oper vyos-neighbors-oper vyos-lldp-oper vyos-routes-oper vyos-bgp-oper \
	vyos-system-oper vyos-ipsec-oper vyos-dhcp-oper vyos-bgp-table-oper vyos-wireguard-oper
# The modules of the gateway's own model, from the fleet package.
FLEET_MODULES := vyos-gnmi-gateway vyos-gnmi-gateway-oper

test:
	go test ./...

# golangci-lint at a pinned version run through go run (the first run fetches
# and builds it), with .golangci.yml.
lint:
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...

# Fetches vyos-1x at the pinned commit.
definitions:
	@if [ "$$(cat $(VYOS_1X)/.pin 2>/dev/null)" != "$(VYOS_1X_COMMIT)" ]; then \
		mkdir -p $(VYOS_1X) && cd $(VYOS_1X) && git init -q && \
		git fetch -q --depth 1 https://github.com/vyos/vyos-1x.git $(VYOS_1X_COMMIT) && \
		git checkout -q FETCH_HEAD && echo $(VYOS_1X_COMMIT) > .pin; \
	fi

# Regenerates the committed schema and YANG modules: the configuration's
# from the definitions, those of state from the state package.
generate: definitions
	go run ./cmd/vyosconf schema -definitions $(VYOS_1X)/interface-definitions \
		-version $(VYOS_VERSION) -commit $(VYOS_1X_COMMIT) > schema/vyos.json.new
	mv schema/vyos.json.new schema/vyos.json
	go run ./cmd/vyosconf yang > yang/vyos.yang
	for m in $(STATE_MODULES) $(FLEET_MODULES); do go run ./cmd/vyosconf yang -module $$m > yang/$$m.yang || exit 1; done

build:
	CGO_ENABLED=0 go build -o bin/vyosconf ./cmd/vyosconf
	CGO_ENABLED=0 go build -o bin/vyos-gnmi ./cmd/vyos-gnmi

# Runs the tests against a real router: VYOS_LAB_URL is the URL of its HTTP
# API and VYOS_LAB_KEY its API key. VYOS_LAB2_URL and VYOS_LAB2_KEY name a
# second router on the same segment as the first one's eth1, for the tests
# that need a neighbour. VYOS_LAB_SLOW=1 adds the tests that wait for the
# commit-confirm timer. VYOS_LAB_IMAGE_URL, the HTTP or HTTPS URL of an
# ISO the router does not hold, adds the tests that install it and delete
# it again; VYOS_LAB_REBOOT=1 with it reboots the router into it and back.
# One package at a time: they share the router.
lab-test:
	go test -count=1 -p 1 -timeout 40m ./internal/labtest/ ./vyosapi/
