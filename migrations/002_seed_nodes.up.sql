-- Demo data: 5000 nodes spread over 500 regions.
-- Region membership is sampled from a normal distribution (Box-Muller, mu=250
-- sigma=80), so regions near the middle end up with a few dozen nodes while the
-- edges get only a handful -- a long tail close to real datacenter sizes, which
-- also makes both region-alert conditions (share unhealthy + customers affected)
-- meaningful.
INSERT INTO nodes (ip_address, customer_id, region_id)
SELECT
    format('10.%s.%s.%s', (i / 65536) % 256, (i / 256) % 256, i % 256),
    format('customer-%s', lpad((1 + floor(random() * 200))::int::text, 3, '0')),
    format('region-%s', lpad(
        greatest(0, least(499,
            round(250 + 80 * sqrt(-2 * ln(1 - random())) * cos(2 * pi() * random()))
        ))::int::text, 3, '0'))
FROM generate_series(1, 5000) AS s(i)
ON CONFLICT (ip_address) DO NOTHING;
