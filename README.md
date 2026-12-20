# gateway

A simple library for discovering the IP address of the default gateway.

Supports both IPv4 and IPv6.

> **Maintenance status:** ✅ Maintained (stable). This library is feature-complete — I accept bug fixes and security patches, but am not adding new features. See [SECURITY.md](SECURITY.md) for how to report vulnerabilities.

### IPv4 Example

```go
package main

import (
    "fmt"

    "github.com/jackpal/gateway"
)

func main() {
    gw, err := gateway.DiscoverGateway()
    if err != nil {
        fmt.Println(err)
    } else {
        fmt.Println("IPv4 Gateway:", gw.String())
   }
}
```

### IPv6 Example

```go
package main

import (
    "fmt"

    "github.com/jackpal/gateway"
)

func main() {
    gw, err := gateway.DiscoverGatewayIPv6()
    if err != nil {
        fmt.Println(err)
    } else {
        fmt.Println("IPv6 Gateway:", gw.String())
   }
}
```

### IPv4 and IPv6 Platform Support

| Platform         | IPv4 | IPv6 |
|------------------|------|------|
| Darwin (macOS)   | ✅   | ✅   |
| Dragonfly        | ✅   | ✅   |
| FreeBSD          | ✅   | ✅   |
| Linux            | ✅   | ✅   |
| NetBSD           | ✅   | ✅   |
| OpenBSD          | ✅   | ✅   |
| Solaris / illumos| ✅   | ✅   |
| Windows          | ✅   | ✅   |

Other platforms return an error.

### Notes & Limitations

- **Error handling:** Use `errors.As` (not `errors.Is`) to match `*ErrNoGateway`, `*ErrCantParse`, `*ErrNotImplemented`, and `*ErrInvalidRouteFileFormat`.
- **IPv6 zone IDs:** Functions return `net.IP`, which cannot carry an IPv6 zone ID; link-local gateways such as `fe80::1` omit their zone.
- **Mobile & advanced routing:** `android` and `ios` compile using the `linux` and `darwin` files, but mobile sandboxes (Android 11+ SELinux, iOS) can restrict routing queries at runtime. Linux Netlink expands `RTA_MULTIPATH` (ECMP) routes, but does not decode `RTA_VIA` or resolve `RTA_NH_ID`-only nexthop objects (IPv6 falls back to `/proc/net/ipv6_route` when Netlink finds no route). Linux IPv4 `/proc/net/route` retains `0.0.0.0` for device-only defaults (per v1.0.8), while Netlink skips gateway-less routes.


## Versions

### v1.2.5

+ Darwin/BSD: resolve `DiscoverInterface()` and `DiscoverInterfaceIPv6()` from `RouteMessage.Index` via `x/net/route` instead of invoking `netstat -rn`; filter out `RTF_HOST`, `RTF_REJECT`, `RTF_BLACKHOLE`, non-`RTF_UP`, cross-family gateways, `::`, and macOS `fe80::` `utun` placeholders; prefer unscoped routes over `RTF_IFSCOPE` on Darwin.
+ Linux: decode `/proc/net/route` using `binary.NativeEndian` (fixes big-endian architectures), filter `RTF_UP` / `!RTF_REJECT` / `*`, sort by metric, and deduplicate IPv4 gateways; prefer Netlink for IPv6 (with `/proc/net/ipv6_route` fallback when Netlink fails or returns `ErrNoGateway`), decode `RTA_MULTIPATH`, filter `rtm_src_len`, `rtm_tos`, and `RTNH_F_DEAD`, retry on `NLM_F_DUMP_INTR`, check `NLMSG_DONE` status, and preserve fallback errors via `%w` and `errors.Join`.
+ Windows: require `0.0.0.0` netmask on IPv4, handle localized multi-word `On-link` gateways safely across encodings, return `ErrNoGateway` for empty `None` tables, skip `On-link` in interface lookups, deduplicate IPv4 gateways, make IPv6 section parsing locale-independent (without aborting on `::` gateways or bleeding into `Persistent Routes:`), sort IPv6 by metric, strip `%zone` suffixes, drop the `::/0` argument from `route print -6`, and propagate `Addrs()` errors.
+ Solaris/Unix `netstat`: require `Routing Table: IPv6` for IPv6 parsers (returning `ErrNoGateway` when absent), reject wrong-family and `::` gateways, skip empty interface names, deduplicate results, support OpenBSD `Iface` header, add per-column bounds checks, and exclude `R`/`B` flags.

### v1.2.4

+ Darwin/BSD: filter `RouteMessage` entries in `DiscoverGateways()` to default routes (`0.0.0.0`/`::` with zero netmask) carrying `RTF_GATEWAY`, avoiding non-default routes such as loopback.

### v1.2.3

+ Update `golang.org/x/net` dependency to v0.65.0 (clears OSV advisories GO-2026-7051 / CVE-2026-97044 and GO-2026-7052 / CVE-2026-97047; neither affects `x/net/route`).

### v1.2.2

+ Linux: fall back to Netlink (`RTM_GETROUTE`) when `/proc/net/route` or `/proc/net/ipv6_route` is unreadable (addresses #52).

### v1.2.1

+ Update `golang.org/x/net` dependency to v0.63.0 (clears Dependabot alert for CVE-2026-25680).

### v1.2.0

+ Add IPv6 gateway discovery: `DiscoverGatewayIPv6()`, `DiscoverGatewaysIPv6()`, `DiscoverInterfaceIPv6()`.
  + Supported on Darwin, BSD variants, Linux, Windows, and Solaris/illumos.
  + **Note**: IPv6 support has been verified on real devices for Linux and Darwin. Other platforms are implemented based on unit tests with synthetic route table data and are considered "best-effort".
+ Deduplicate results from `DiscoverGateways()` and `DiscoverGatewaysIPv6()`.

### v1.1.2

+ Fix metric parsing in localized Windows versions (e.g., Spanish).
+ Standardize test file naming (use `_test.go` suffix).
+ Update dependencies and Go version to 1.26.0.

### v1.1.1

+ Filter out On-link gateways. This is a Windows-specific feature. On-link gateways aren't currently connected to the Internet.

### v1.1.0

+ Add `func DiscoverGateways() ([]net.IP, error)`. This func returns an array of gateways that contains at least one gateway. Otherwise returns an error.
+ Update to go version 1.24.2
+ Update dependencies to latest versions. (There was an x/net security warning.)

### v1.0.16

Update x/net dependency. This was done to squelch a github security
alert caused by depending upon an old version of x/net.

### v1.0.15

Update dependencies to latest versions. This was done to squelch a github security
alert caused by depending upon an old version of x/net. This is the first time I've
updated module versions, the tests pass, so hopefully everything's good.

### v1.0.14

+ [Fix panic when interface not set in Solaris `netstat -rn` output.](https://github.com/jackpal/gateway/pull/42)

### v1.0.13

+ Add tools/check-cross-compile.sh to check that the code compiles for various OSs.
+ Fix compilation errors exposed by tools/check-cross-compile.sh.

### v1.0.12

+ If there are multiple default gateways, Windows now returns the gateway with the lowest metric.
+ Fix solaris build break. (In theory, IDK how to test this easily.)
+ Upgrade to golang 1.21
+ Upgrade golang.org/x/net version, makes dependabot happy. Probably was not any actual security
  issue because gateway doesn't use any of the APIs of golang.org/x/net that had security issues.

### v1.0.11

+ Implement DiscoverInterface for BSD-like OSes.

### v1.0.10

+ Fix non-BSD-based builds.
  

### v1.0.9

+ Add go.mod and go.sum files.
+ Use "golang.org/x/net/route" to implement all BSD variants.
  + As a side effect this adds support for Dragonfly and NetBSD. 
+ Add example to README.
+ Remove broken continuous integration.

### v1.0.8

+ Add support for OpenBSD
+ Linux parser now supports gateways with an IP address of 0.0.0.0
+ Fall back to `netstat` on darwin systems if `route` fails.
+ Simplify Linux /proc/net/route parsers.
