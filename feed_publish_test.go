package hivego

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v2"
)

// The operation below is a real mainnet feed_publish, broadcast by the
// blocktrades witness in block 112,427,908 (trx
// 7598db818b5b1c0d0b461fc3ee5f1fbf176c99f1). Its publisher, rate and field
// order come from the chain. Note that its signer serialized assets in the
// LEGACY form, so its signature and transaction id cannot verify this
// library's hf26 bytes -- TestSerializeTxMatchesAcceptedTransaction does that,
// on a transaction this library itself signed.
const (
	feedRefNum    = 33666
	feedRefPrefix = 3879063333
	feedExpiry    = "2026-12-11T10:28:30"
	mainnetChain  = "beeab0de00000000000000000000000000000000000000000000000000000000"
)

func feedPublishTx() HiveTransaction {
	return HiveTransaction{
		RefBlockNum:    feedRefNum,
		RefBlockPrefix: feedRefPrefix,
		Expiration:     feedExpiry,
		Operations: []HiveOperation{
			FeedPublishOperation{
				Publisher: "blocktrades",
				ExchangeRate: Price{
					Base:  "0.028 HBD",
					Quote: "1.000 HIVE",
				},
			},
		},
	}
}

// TestSerializeTxMatchesAcceptedTransaction is the check that matters for the
// whole serializer: it recovers a signature from a transaction the chain
// accepted, over bytes this library produced, and requires the signer's public
// key to come back.
//
// The transaction is an accepted VSC gateway withdrawal (trx
// d4ed7a7d307c7173c52b01c13c4ede843b64a714, block 112,359,085), signed by
// go-vsc-node with this library, and it carries assets in two different
// operations. Both its transaction id and its signatures therefore pin the
// hf26 asset form as chain-valid.
//
// A byte comparison against a node would NOT do this job:
// get_transaction_hex answers in the legacy asset form (precision byte plus
// 7-byte symbol) whichever API serves it, while this library writes the hf26
// form (amount plus asset_num). hived accepts either, and reports the
// transaction id over whichever form the client submitted. So a hex diff at
// the asset tail is expected and means nothing; only recovery, or the chain's
// own transaction id, tells you the bytes are valid.
func TestSerializeTxMatchesAcceptedTransaction(t *testing.T) {
	const (
		acceptedTxId   = "d4ed7a7d307c7173c52b01c13c4ede843b64a714"
		acceptedSig    = "207963b75b4ed9d82beca67071ad44d51c4482ed2f401ca0852ecf148ec2657789563bdd95fd31cb7e65d36a063460ad6623e6727e6fa62caeff57a0d36d40f1ed"
		acceptedSigner = "STM6VtiVwBunrcKzvdd1rgbKbuubSUoCQgrcqgmJxX15Eaug9o5vu"
	)
	tx := HiveTransaction{
		RefBlockNum:    30376,
		RefBlockPrefix: 624516871,
		Expiration:     "2026-12-09T00:48:09",
		Operations: []HiveOperation{
			CustomJsonOperation{
				RequiredAuths:        []string{"vsc.gateway"},
				RequiredPostingAuths: []string{},
				Id:                   "vsc.actions",
				Json:                 `{"ops":["287ca2b695e551701142f3c164c9ac17bcad690f","61ec1643235c9cc2d3812d63b4de5141a5bbd750"],"cleared_ops":""}`,
			},
			TransferOperation{From: "vsc.gateway", To: "fjworld", Amount: "35.000 HIVE", Memo: ""},
			TransferFromSavings{
				From: "vsc.gateway", To: "vsc.gateway", Amount: "1.049 HBD",
				Memo: "Unstaking 1.049 HBD from 1 transactions", RequestId: 112359080,
			},
		},
	}

	txid, err := tx.GenerateTrxId()
	if err != nil {
		t.Fatalf("GenerateTrxId: %v", err)
	}
	if txid != acceptedTxId {
		t.Fatalf("transaction id mismatch with the chain:\n got  %s\n want %s", txid, acceptedTxId)
	}

	serialized, err := SerializeTx(tx)
	if err != nil {
		t.Fatalf("SerializeTx: %v", err)
	}
	digest, err := HashTxForSig(serialized, mainnetChain)
	if err != nil {
		t.Fatalf("HashTxForSig: %v", err)
	}
	sig, err := hex.DecodeString(acceptedSig)
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	pub, _, err := secp256k1.RecoverCompact(sig, digest)
	if err != nil {
		t.Fatalf("recover signature: %v", err)
	}
	got := GetPublicKeyString(pub)
	if got == nil || *got != acceptedSigner {
		t.Fatalf("signature does not recover to the signer:\n got  %v\n want %s", got, acceptedSigner)
	}
}

// TestFeedPublishSerializeOp pins the bytes, so a regression is reported at
// the operation rather than only through the recovery test above.
func TestFeedPublishSerializeOp(t *testing.T) {
	op := feedPublishTx().Operations[0]
	got, err := op.SerializeOp()
	if err != nil {
		t.Fatalf("SerializeOp: %v", err)
	}

	// 07                    feed_publish op id
	// 0b "blocktrades"      publisher
	// 1c00000000000000      base amount 28
	// 0320bcbe              HBD  asset_num 3200000003 LE
	// e803000000000000      quote amount 1000
	// 2320bcbe              HIVE asset_num 3200000035 LE
	//
	// hived's own serialization of this same operation, from
	// condenser_api.get_transaction_hex, is
	//
	//   ...01 07 0b "blocktrades" 1c00000000000000 0353424400000000
	//                             e803000000000000 03535445454d000000
	//
	// identical except in the two asset fields, where hived used the legacy
	// form (precision byte plus the 7-byte pre-rename symbol, "SBD" and
	// "STEEM") and this library uses the hf26 form. That pins the op id, the
	// publisher, and base-before-quote against hived itself.
	want := "070b626c6f636b7472616465731c000000000000000320bcbee8030000000000002320bcbe"
	if hex.EncodeToString(got) != want {
		t.Fatalf("serialized op mismatch:\n got  %s\n want %s", hex.EncodeToString(got), want)
	}
}

// A malformed leg must fail closed rather than emit a half-written operation
// with a nil error.
func TestFeedPublishRejectsBadAsset(t *testing.T) {
	for _, tc := range []struct {
		name string
		rate Price
		want string
	}{
		{"bad base", Price{Base: "0.028 XYZ", Quote: "1.000 HIVE"}, "exchange_rate.base"},
		{"bad quote", Price{Base: "0.028 HBD", Quote: "nonsense"}, "exchange_rate.quote"},
		{"empty base", Price{Base: "", Quote: "1.000 HIVE"}, "exchange_rate.base"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := FeedPublishOperation{Publisher: "alice", ExchangeRate: tc.rate}
			if _, err := op.SerializeOp(); err == nil {
				t.Fatal("expected an error")
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not name %q", err, tc.want)
			}
		})
	}
}

func TestFeedPublishOpName(t *testing.T) {
	if got := (FeedPublishOperation{}).OpName(); got != "feed_publish" {
		t.Fatalf("OpName = %q", got)
	}
	id, err := opIdB("feed_publish")
	if err != nil {
		t.Fatalf("opIdB: %v", err)
	}
	if id != 7 {
		t.Fatalf("feed_publish op id = %d, want 7", id)
	}
}
