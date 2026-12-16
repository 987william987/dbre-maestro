-- Demo target for documentation screenshots: an invented analytics database. No real data.
CREATE TABLE page_views (
  id bigserial PRIMARY KEY,
  visitor_id bigint NOT NULL,
  path text NOT NULL,
  referrer text,
  viewed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_page_views_viewed_at ON page_views (viewed_at);

CREATE TABLE daily_metrics (
  metric_date date NOT NULL,
  metric text NOT NULL,
  value numeric(18, 4) NOT NULL,
  PRIMARY KEY (metric_date, metric)
);

INSERT INTO page_views (visitor_id, path, referrer, viewed_at)
SELECT g % 3000, '/products/' || (g % 300), CASE WHEN g % 3 = 0 THEN 'https://search.example.com' END, now() - (g || ' minutes')::interval
FROM generate_series(1, 30000) g;

INSERT INTO daily_metrics (metric_date, metric, value)
SELECT current_date - d, m, (d * 17 + length(m) * 101) % 5000
FROM generate_series(0, 89) d, unnest(ARRAY['visitors', 'orders', 'revenue_usd', 'conversion_rate']) m;

ANALYZE;
