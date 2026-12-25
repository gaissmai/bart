# Test data

`prefixes.txt.gz` is the full Internet routing table of the tests and
benchmarks: a snapshot of the table of [bgp.tools](https://bgp.tools),
fetched on 2026-12-09 and used with their permission.

It holds only the prefixes, no ASNs or other fields: those seen by at
least 1,000 collectors of bgp.tools, one prefix per line, IPv4 then IPv6,
each in numeric order. 1,079,475 IPv4 and 263,049 IPv6 prefixes.

To refresh it, fetch the dump with a User-Agent that names you, as
bgp.tools asks (https://bgp.tools/kb/api), at most once:

    curl -A "bart test data - you@example.org" -o table.jsonl \
        https://bgp.tools/table.jsonl

and convert it, in this directory:

    python3 - table.jsonl <<'PY' | gzip -9 -n > prefixes.txt.gz
    import json, ipaddress, sys
    best = {}
    with open(sys.argv[1]) as f:
        for line in f:
            r = json.loads(line)
            best[r['CIDR']] = max(best.get(r['CIDR'], 0), r['Hits'])
    nets = [ipaddress.ip_network(k) for k, h in best.items() if h >= 1000]
    nets.sort(key=lambda n: (n.version, int(n.network_address), n.prefixlen))
    print('\n'.join(map(str, nets)))
    PY

All numbers in the README, the Changelog and the guide in docs/ that
are measured on this table have to be measured again after a refresh.
