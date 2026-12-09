package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"time"

	_ "github.com/duckdb/duckdb-go/v2"
	flowctlv1 "github.com/withObsrvr/flow-proto/go/gen/flowctl/v1"
	"github.com/withObsrvr/flowctl-sdk/pkg/consumer"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

const inputType = "trustless_work.fee_transfers.v1"

func main() {
	dbPath := os.Getenv("DUCKDB_PATH")
	if dbPath == "" {
		dbPath = "./trustless-work-fees.duckdb"
	}
	db, err := sql.Open("duckdb", dbPath)
	if err != nil {
		log.Fatalf("open DuckDB: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := initSchema(db); err != nil {
		log.Fatalf("initialize DuckDB: %v", err)
	}

	consumer.Run(consumer.ConsumerConfig{
		ConsumerName: "Trustless Work Fee DuckDB Sink",
		InputTypes:   []string{inputType},
		OnEvent: func(ctx context.Context, event *flowctlv1.Event) error {
			if event.GetType() != inputType {
				return fmt.Errorf("unsupported event type %q", event.GetType())
			}
			var batch structpb.Struct
			if err := proto.Unmarshal(event.GetPayload(), &batch); err != nil {
				return fmt.Errorf("decode fee transfer batch: %w", err)
			}
			if err := insertBatch(db, &batch); err != nil {
				return err
			}
			if records, ok := batch.AsMap()["records"].([]any); ok {
				log.Printf("Stored batch with %d fee transfers", len(records))
			}
			return nil
		},
	})
}

func initSchema(db *sql.DB) error {
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS trustless_work_fee_transfers (
  transfer_id VARCHAR PRIMARY KEY,
  network VARCHAR NOT NULL,
  ledger_sequence UBIGINT NOT NULL,
  closed_at TIMESTAMP NOT NULL,
  transaction_hash VARCHAR NOT NULL,
  operation_index UINTEGER NOT NULL,
  event_index UINTEGER NOT NULL,
  from_address VARCHAR NOT NULL,
  to_address VARCHAR NOT NULL,
  asset_type VARCHAR NOT NULL,
  asset_code VARCHAR,
  asset_issuer VARCHAR,
  fee_amount DECIMAL(38, 7) NOT NULL,
  contract_id VARCHAR NOT NULL,
  inserted_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_tw_fee_transfers_closed_at
  ON trustless_work_fee_transfers(closed_at);
CREATE INDEX IF NOT EXISTS idx_tw_fee_transfers_asset
  ON trustless_work_fee_transfers(asset_code, asset_issuer);
CREATE INDEX IF NOT EXISTS idx_tw_fee_transfers_to
  ON trustless_work_fee_transfers(to_address);

CREATE OR REPLACE VIEW trustless_work_daily_fee_revenue_180d AS
SELECT
  date_trunc('day', closed_at) AS day,
  coalesce(nullif(asset_code, ''), 'XLM') AS token_symbol,
  count(DISTINCT transaction_hash) AS fee_generating_transactions,
  sum(fee_amount) AS daily_fee_amount,
  sum(fee_amount) / 0.003 AS daily_estimated_released_volume
FROM trustless_work_fee_transfers
WHERE closed_at >= current_date - INTERVAL '180' DAY
GROUP BY 1, 2;

CREATE OR REPLACE VIEW trustless_work_cumulative_fee_revenue_360d AS
WITH daily_fees AS (
  SELECT
    date_trunc('day', closed_at) AS day,
    coalesce(nullif(asset_code, ''), 'XLM') AS token_symbol,
    sum(fee_amount) AS daily_fee_amount,
    sum(fee_amount) / 0.003 AS daily_estimated_released_volume
  FROM trustless_work_fee_transfers
WHERE closed_at >= current_date - INTERVAL '360' DAY
  GROUP BY 1, 2
)
SELECT
  day,
  token_symbol,
  daily_fee_amount,
  sum(daily_fee_amount) OVER (
    PARTITION BY token_symbol ORDER BY day
    ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW
  ) AS cumulative_fee_amount,
  daily_estimated_released_volume,
  sum(daily_estimated_released_volume) OVER (
    PARTITION BY token_symbol ORDER BY day
    ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW
  ) AS cumulative_estimated_released_volume
FROM daily_fees;

CREATE OR REPLACE VIEW trustless_work_revenue_by_asset_360d AS
SELECT
  coalesce(nullif(asset_code, ''), 'XLM') AS token_symbol,
  nullif(asset_issuer, '') AS asset_issuer,
  asset_type,
  count(*) AS transfer_rows,
  count(DISTINCT transaction_hash) AS fee_generating_transactions,
  count(DISTINCT from_address) AS unique_fee_sources,
  sum(fee_amount) AS total_fee_amount,
  sum(fee_amount) / 0.003 AS estimated_released_volume,
  min(closed_at) AS first_seen_at,
  max(closed_at) AS last_seen_at
FROM trustless_work_fee_transfers
WHERE closed_at >= current_date - INTERVAL '360' DAY
GROUP BY 1, 2, 3;
`)
	return err
}

func insertBatch(db *sql.DB, batch *structpb.Struct) error {
	values := batch.AsMap()
	items, ok := values["records"].([]any)
	if !ok {
		return fmt.Errorf("fee transfer batch has no records array")
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin batch: %w", err)
	}
	defer tx.Rollback()

	const insert = `INSERT INTO trustless_work_fee_transfers (
  transfer_id, network, ledger_sequence, closed_at, transaction_hash,
  operation_index, event_index, from_address, to_address, asset_type,
  asset_code, asset_issuer, fee_amount, contract_id
) VALUES (?, ?, CAST(? AS UBIGINT), CAST(? AS TIMESTAMP), ?,
  CAST(? AS UINTEGER), CAST(? AS UINTEGER), ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''),
  CAST(? AS DECIMAL(38, 7)), ?)
ON CONFLICT (transfer_id) DO NOTHING`
	for i, item := range items {
		record, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("record %d is not an object", i)
		}
		field := func(name string) (string, error) {
			value, ok := record[name].(string)
			if !ok {
				return "", fmt.Errorf("record %d field %q is not a string", i, name)
			}
			return value, nil
		}
		id, err := field("transfer_id")
		if err != nil {
			return err
		}
		network, err := field("network")
		if err != nil {
			return err
		}
		ledger, err := field("ledger_sequence")
		if err != nil {
			return err
		}
		closedAt, err := field("closed_at")
		if err != nil {
			return err
		}
		parsedTime, err := time.Parse(time.RFC3339Nano, closedAt)
		if err != nil {
			return fmt.Errorf("record %d invalid closed_at: %w", i, err)
		}
		txHash, err := field("transaction_hash")
		if err != nil {
			return err
		}
		opIndex, err := field("operation_index")
		if err != nil {
			return err
		}
		eventIndex, err := field("event_index")
		if err != nil {
			return err
		}
		from, err := field("from_address")
		if err != nil {
			return err
		}
		to, err := field("to_address")
		if err != nil {
			return err
		}
		assetType, err := field("asset_type")
		if err != nil {
			return err
		}
		assetCode, err := field("asset_code")
		if err != nil {
			return err
		}
		assetIssuer, err := field("asset_issuer")
		if err != nil {
			return err
		}
		amount, err := field("fee_amount")
		if err != nil {
			return err
		}
		contractID, err := field("contract_id")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(insert, id, network, ledger, parsedTime, txHash,
			opIndex, eventIndex, from, to, assetType, assetCode, assetIssuer, amount, contractID); err != nil {
			return fmt.Errorf("insert transfer %q: %w", id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit fee transfer batch: %w", err)
	}
	return nil
}
