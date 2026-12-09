package main

import (
	"fmt"
	"log"
	"os"
	"sync/atomic"

	"github.com/stellar/go-stellar-sdk/xdr"
	"github.com/withObsrvr/flowctl-sdk/pkg/stellar"
	"github.com/withObsrvr/flowctl/examples/trustless-work-fee-indexer/internal/fees"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

const defaultFeeAccount = "GBWWSOATPLIC72ZBOIM7WJCT7VCAHNWW4QUBZ2H4FORMCCIUM5ZVKSZN"

func main() {
	feeAccount := os.Getenv("FEE_ACCOUNT")
	if feeAccount == "" {
		feeAccount = defaultFeeAccount
	}
	var processedLedgers atomic.Uint64
	stellar.Run(stellar.ProcessorConfig{
		ProcessorName: "Trustless Work Fee Indexer",
		OutputType:    fees.OutputType,
		ProcessLedger: func(passphrase string, ledger xdr.LedgerCloseMeta) (proto.Message, error) {
			processed := processedLedgers.Add(1)
			if processed%1000 == 0 {
				log.Printf("Processed %d ledgers through ledger %d", processed, ledger.LedgerSequence())
			}
			transfers, err := fees.FromLedger(passphrase, feeAccount, ledger)
			if err != nil {
				return nil, err
			}
			if len(transfers) == 0 {
				return nil, nil
			}
			log.Printf("Found %d fee transfers in ledger %d", len(transfers), ledger.LedgerSequence())
			records := make([]any, 0, len(transfers))
			for _, transfer := range transfers {
				records = append(records, map[string]any{
					"transfer_id": transfer.ID, "network": transfer.Network,
					"ledger_sequence": fmt.Sprint(transfer.LedgerSequence), "closed_at": transfer.ClosedAt,
					"transaction_hash": transfer.TransactionHash, "operation_index": fmt.Sprint(transfer.OperationIndex),
					"event_index": fmt.Sprint(transfer.EventIndex), "from_address": transfer.From,
					"to_address": transfer.To, "asset_type": transfer.AssetType,
					"asset_code": transfer.AssetCode, "asset_issuer": transfer.AssetIssuer,
					"fee_amount": transfer.Amount, "contract_id": transfer.ContractID,
				})
			}
			return structpb.NewStruct(map[string]any{
				"schema":      "trustless_work.fee_transfer_batch.v1",
				"fee_account": feeAccount,
				"records":     records,
			})
		},
	})
}
