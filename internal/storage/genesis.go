package storage

import (
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/daa"
	"github.com/vavassxx/rosariaconnect/internal/economics"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

// DefaultGenesisPubHex is the secp256k1 generator point G (compressed) used for deterministic
// regtest/devnet genesis coinbase outputs.
const DefaultGenesisPubHex = "0279be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798"

// DefaultGenesis returns the deterministic genesis block for networkID.
func DefaultGenesis(networkID uint32) (types.Block, error) {
	pub, err := crypto.ParsePubKeyHex(DefaultGenesisPubHex)
	if err != nil {
		return types.Block{}, err
	}
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: networkID,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: []byte("RosariaConnect Genesis")}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward, RecipientPubKey: pub[:]}},
	}
	return types.Block{
		Header: types.BlockHeader{
			Version:    types.CurrentSchemaVersion,
			NetworkID:  networkID,
			Height:     0,
			MerkleRoot: types.ComputeMerkleRoot(networkID, types.CurrentSchemaVersion, []types.Hash{cb.TxID()}),
			Timestamp:  1765650000,
			Bits:       pow.RegtestBits,
		},
		Transactions: []types.Tx{cb},
	}, nil
}

// OpenNetwork opens a chain database configured for regtest (sha256d) or devnet (testnet + Argon2id + DAA).
func OpenNetwork(dbPath string, networkID uint32) (*Store, error) {
	return OpenNetworkWithPruning(dbPath, networkID, 0)
}

// OpenNetworkWithPruning opens a chain database with optional bounded block history (keepRecent > 0).
func OpenNetworkWithPruning(dbPath string, networkID uint32, keepRecent uint64) (*Store, error) {
	gen, err := DefaultGenesis(networkID)
	if err != nil {
		return nil, err
	}
	opts := Options{
		PoWFunc:          pow.HashSHA256d,
		KeepRecentBlocks: keepRecent,
		SubsidyFn:        func(h uint64) uint64 { return economics.BlockSubsidy(networkID, h) },
	}
	if networkID == types.NetworkTestnet {
		p := daa.DevnetParams()
		opts.PoWFunc = pow.HashArgon2id
		opts.DAAParams = &p
	}
	return OpenWithOptions(dbPath, networkID, gen, ledger.RegtestBlockReward, opts)
}
