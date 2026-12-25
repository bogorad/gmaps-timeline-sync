system := arch() + "-linux"

default:
    @just --list

build:
    nix build -L --no-update-lock-file .#gmaps-timeline-sync .#gmaps-timeline-login

test:
    go test ./...
    node --test login_test.mjs places_test.mjs

fmt:
    gofmt -w *.go
    nixfmt flake.nix nix/*.nix

# All checks except the VM test.
check:
    go vet ./...
    test -z "$(gofmt -l .)"
    just test
    nix build -L --no-link --no-update-lock-file \
        .#checks.{{ system }}.package .#checks.{{ system }}.login .#checks.{{ system }}.format \
        .#checks.{{ system }}.node-tests .#checks.{{ system }}.home \
        .#checks.{{ system }}.nixos

# Needs KVM.
vm-test:
    nix build -L --no-link --no-update-lock-file .#checks.{{ system }}.vm-test
