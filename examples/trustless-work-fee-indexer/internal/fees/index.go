// Package fees extracts the same Stellar Asset Contract transfer facts used by
// the supplied Dune queries.
package fees

import (
	"fmt"
	"io"
	"reflect"

	"github.com/stellar/go-stellar-sdk/amount"
	"github.com/stellar/go-stellar-sdk/ingest"
	"github.com/stellar/go-stellar-sdk/support/contractevents"
	"github.com/stellar/go-stellar-sdk/xdr"
)

const OutputType = "trustless_work.fee_transfers.v1"

// Transfer is one successful SAC transfer into the configured fee account.
// Amount is a decimal string with Stellar's seven-place precision.
type Transfer struct {
	ID              string
	Network         string
	LedgerSequence  uint32
	ClosedAt        string
	TransactionHash string
	OperationIndex  uint32
	EventIndex      uint32
	From            string
	To              string
	AssetType       string
	AssetCode       string
	AssetIssuer     string
	Amount          string
	ContractID      string
}

// FromLedger extracts fee transfers from successful Soroban invocations. This
// follows Stellar ETL's asset_balance_changes construction: successful
// diagnostic events, classified as SAC transfer/mint/clawback/burn, with only
// transfer rows retained by the Dune queries.
func FromLedger(passphrase, feeAccount string, ledger xdr.LedgerCloseMeta) ([]Transfer, error) {
	reader, err := ingest.NewLedgerTransactionReaderFromLedgerCloseMeta(passphrase, ledger)
	if err != nil {
		return nil, fmt.Errorf("create ledger transaction reader: %w", err)
	}
	defer reader.Close()

	var out []Transfer
	for {
		tx, readErr := reader.Read()
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return nil, fmt.Errorf("read ledger %d transaction: %w", ledger.LedgerSequence(), readErr)
		}
		if !tx.Result.Successful() {
			continue
		}

		operations := tx.Envelope.Operations()
		invokeIndexes := make([]uint32, 0, len(operations))
		for i, op := range operations {
			if op.Body.Type == xdr.OperationTypeInvokeHostFunction {
				invokeIndexes = append(invokeIndexes, uint32(i))
			}
		}
		if len(invokeIndexes) == 0 {
			continue
		}

		diagnosticEvents, err := tx.GetDiagnosticEvents()
		if err != nil {
			return nil, fmt.Errorf("read diagnostic events in tx %s: %w", tx.Hash.HexString(), err)
		}
		// Dune's field is generated from successful diagnostic contract events.
		// Keep the success filter and operation-local event boundary explicit.
		for _, opIndex := range invokeIndexes {
			opEvents, err := tx.GetContractEventsForOperation(opIndex)
			if err != nil {
				return nil, fmt.Errorf("read contract events in tx %s operation %d: %w", tx.Hash.HexString(), opIndex, err)
			}
			for eventIndex, event := range opEvents {
				if event.Type != xdr.ContractEventTypeContract || !hasSuccessfulDiagnostic(diagnosticEvents, event) {
					continue
				}
				sacEvent, err := contractevents.NewStellarAssetContractEvent(&event, passphrase)
				if err != nil || sacEvent.GetType() != contractevents.EventTypeTransfer {
					continue
				}
				transfer, ok := sacEvent.(*contractevents.TransferEvent)
				if !ok || transfer.To != feeAccount || !positive(transfer.Amount) {
					continue
				}

				assetType, assetCode, assetIssuer := "", "", ""
				if err := transfer.GetAsset().Extract(&assetType, &assetCode, &assetIssuer); err != nil {
					return nil, fmt.Errorf("decode asset for tx %s operation %d: %w", tx.Hash.HexString(), opIndex, err)
				}
				id := fmt.Sprintf("pubnet:%s:%d:%d", tx.Hash.HexString(), opIndex, eventIndex)
				out = append(out, Transfer{
					ID: id, Network: "pubnet", LedgerSequence: ledger.LedgerSequence(),
					ClosedAt:        ledger.ClosedAt().UTC().Format("2006-01-02T15:04:05.999999999Z07:00"),
					TransactionHash: tx.Hash.HexString(), OperationIndex: opIndex,
					EventIndex: uint32(eventIndex), From: transfer.From, To: transfer.To,
					AssetType: assetType, AssetCode: assetCode, AssetIssuer: assetIssuer,
					Amount: amount.String128(transfer.Amount), ContractID: xdr.Hash(*event.ContractId).HexString(),
				})
			}
		}
	}
	return out, nil
}

func hasSuccessfulDiagnostic(diagnostics []xdr.DiagnosticEvent, event xdr.ContractEvent) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.InSuccessfulContractCall && reflect.DeepEqual(diagnostic.Event, event) {
			return true
		}
	}
	return false
}

func positive(value xdr.Int128Parts) bool {
	return value.Hi > 0 || (value.Hi == 0 && value.Lo > 0)
}
