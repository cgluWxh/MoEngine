from __future__ import annotations

import re
from dataclasses import dataclass
from ipaddress import ip_address
from urllib.parse import urlsplit

_LABEL = re.compile(
    r"^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$"
)


def normalize_hostname(value: str) -> str:
    """Lowercase, strip trailing dots and IDNA-normalize a hostname."""
    hostname = value.strip().rstrip(".").lower()
    if not hostname:
        raise ValueError("Hostname must not be empty")
    try:
        hostname = hostname.encode("idna").decode("ascii")
    except UnicodeError as exc:
        raise ValueError(f"Invalid hostname: {value!r}") from exc
    return hostname


def hostname_of(host: str) -> str:
    """Extract and normalize the hostname from a Host header that may include a port.

    Never split the value on ':' directly; IPv6 literals and ports are handled by
    urlsplit. An unparseable value yields an empty string.
    """
    parsed = urlsplit(f"//{host.strip()}")
    if parsed.hostname is None:
        return ""
    try:
        return normalize_hostname(parsed.hostname)
    except ValueError:
        return ""


@dataclass(frozen=True, slots=True)
class HostClaim:
    raw: str
    hostname: str
    bare: bool


def parse_host_claim(raw: str) -> HostClaim:
    """Parse and syntax-validate a raw host claim.

    Ports are dropped (matching uses the hostname only). A claim without any dot is
    a bare prefix; a claim containing a dot is treated as a complete hostname.
    Raises ValueError for empty values, wildcards, scheme/path/userinfo, IP literals
    and invalid IDNA.
    """
    value = raw.strip()
    if not value:
        raise ValueError("Host claim must not be empty")
    if any(ch in value for ch in ("*", "?", " ", "\t", "\n", "\r")):
        raise ValueError(f"Invalid host claim: {raw!r}")
    parsed = urlsplit(f"//{value}")
    if parsed.username is not None or parsed.password is not None:
        raise ValueError(f"Host claim must not contain user info: {raw!r}")
    if parsed.path or parsed.query or parsed.fragment:
        raise ValueError(
            f"Host claim must not contain a scheme, path, query or fragment: {raw!r}"
        )
    if parsed.hostname is None:
        raise ValueError(f"Invalid host claim: {raw!r}")
    hostname = normalize_hostname(parsed.hostname)
    if hostname.startswith(".") or ".." in hostname:
        raise ValueError(f"Invalid host claim: {raw!r}")
    if not _LABEL.fullmatch(hostname):
        raise ValueError(f"Invalid host claim: {raw!r}")
    try:
        ip_address(hostname)
    except ValueError:
        pass
    else:
        raise ValueError(f"IP literal host claims are not allowed: {raw!r}")
    return HostClaim(raw=raw, hostname=hostname, bare="." not in hostname)


def resolve_host_claim(raw: str, platform_hostname: str) -> str:
    """Resolve a raw claim to the exact hostname used for routing."""
    claim = parse_host_claim(raw)
    if claim.bare:
        return f"{claim.hostname}.{platform_hostname}"
    return claim.hostname


__all__ = ["HostClaim", "hostname_of", "normalize_hostname", "parse_host_claim", "resolve_host_claim"]
