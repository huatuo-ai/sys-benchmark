-- Copyright 2026 The HuaTuo Authors
-- Licensed under the Apache License, Version 2.0.
SET 'execution.runtime-mode' = 'streaming';
SET 'execution.attached' = 'false';
SET 'pipeline.name' = 'huatuo-benchmark';
SET 'parallelism.default' = '2';
SET 'pipeline.operator-chaining.enabled' = 'false';
SET 'restart-strategy.type' = 'none';
CREATE TABLE source_data (id BIGINT) WITH (
  'connector' = 'datagen',
  'rows-per-second' = '1000000000',
  'fields.id.min' = '0',
  'fields.id.max' = '1'
);
CREATE TABLE output_data (bucket BIGINT, total BIGINT) WITH ('connector' = 'blackhole');
CREATE VIEW values_data AS
SELECT CAST(RAND(42) * 128 AS BIGINT) AS bucket,
       CAST(RAND(43) * 1000 AS BIGINT) AS score
FROM source_data;
INSERT INTO output_data
SELECT bucket, SUM(score) FROM values_data GROUP BY bucket;
