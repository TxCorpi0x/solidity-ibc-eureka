// Command manual_relay provides script-friendly primitives for manual Eureka
// relay flows so operators can run send, relay-build, and submit steps
// deterministically without the fully automated relayer loop.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/big"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cosmos/gogoproto/proto"

	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/tx"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	"github.com/cosmos/cosmos-sdk/crypto/keyring"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdktx "github.com/cosmos/cosmos-sdk/types/tx"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	transfertypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	channeltypesv2 "github.com/cosmos/ibc-go/v10/modules/core/04-channel/v2/types"

	grpc "google.golang.org/grpc"
	insecure "google.golang.org/grpc/credentials/insecure"

	"github.com/cosmos/solidity-ibc-eureka/packages/go-abigen/ics20transfer"
	"github.com/srdtrk/solidity-ibc-eureka/e2e/v8/chainconfig"
	"github.com/srdtrk/solidity-ibc-eureka/e2e/v8/ethereum"
	"github.com/srdtrk/solidity-ibc-eureka/e2e/v8/relayer"
	"github.com/srdtrk/solidity-ibc-eureka/e2e/v8/types/erc20"
	relayertypes "github.com/srdtrk/solidity-ibc-eureka/e2e/v8/types/relayer"
)

type multiFlag []string

func (f *multiFlag) String() string {
	return strings.Join(*f, ",")
}

func (f *multiFlag) Set(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return errors.New("value cannot be empty")
	}
	*f = append(*f, v)
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}

	switch args[0] {
	case "relay-by-tx":
		return runRelayByTx(args[1:])
	case "send-eth-transfer":
		return runSendEthereumTransfer(args[1:])
	case "send-cosmos-transfer":
		return runSendCosmosTransfer(args[1:])
	case "submit-eth":
		return runSubmitEthereum(args[1:])
	case "submit-cosmos":
		return runSubmitCosmos(args[1:])
	case "help", "-h", "--help":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func printUsage() {
	fmt.Println("manual_relay: helper for manual Eureka relay flows")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  go run ./cmd/manual_relay <subcommand> [flags]")
	fmt.Println()
	fmt.Println("Subcommands:")
	fmt.Println("  relay-by-tx     Call relayer RelayByTx and print tx bytes as hex")
	fmt.Println("  send-eth-transfer     Trigger the first ICS20 transfer on Ethereum")
	fmt.Println("  send-cosmos-transfer  Trigger the first ICS20 transfer on Cosmos")
	fmt.Println("  submit-eth      Submit relayer tx bytes to an EVM chain")
	fmt.Println("  submit-cosmos   Decode/sign/submit relayer tx body bytes to Cosmos")
	fmt.Println()
	fmt.Println("Notes:")
	fmt.Println("  - For Ethereum tx IDs use --source-tx-id 0x...")
	fmt.Println("  - For Cosmos tx IDs use --source-tx-id <txhash-string> (64-char hex accepted with or without 0x)")
	fmt.Println("  - Output is JSON so it can be piped through jq")
}

func runSendEthereumTransfer(args []string) error {
	fs := flag.NewFlagSet("send-eth-transfer", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	var ethRPC string
	var privateKeyHex string
	var ics20Address string
	var erc20Address string
	var sourceClientID string
	var receiver string
	var amountStr string
	var memo string
	var timeoutSeconds uint64

	fs.StringVar(&ethRPC, "eth-rpc", "", "Ethereum RPC URL")
	fs.StringVar(&privateKeyHex, "private-key", "", "Hex private key for the sender account (0x optional)")
	fs.StringVar(&ics20Address, "ics20", "", "ICS20Transfer contract address")
	fs.StringVar(&erc20Address, "erc20", "", "ERC20 token contract address")
	fs.StringVar(&sourceClientID, "source-client-id", "", "Source client ID (typically ethereum-side client ID)")
	fs.StringVar(&receiver, "receiver", "", "Destination receiver address on Cosmos")
	fs.StringVar(&amountStr, "amount", "", "Transfer amount in base units (integer)")
	fs.StringVar(&memo, "memo", "", "Optional transfer memo")
	fs.Uint64Var(&timeoutSeconds, "timeout-seconds", 1800, "Timeout from now in seconds")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if ethRPC == "" {
		return errors.New("--eth-rpc is required")
	}
	if privateKeyHex == "" {
		return errors.New("--private-key is required")
	}
	if ics20Address == "" {
		return errors.New("--ics20 is required")
	}
	if erc20Address == "" {
		return errors.New("--erc20 is required")
	}
	if sourceClientID == "" {
		return errors.New("--source-client-id is required")
	}
	if receiver == "" {
		return errors.New("--receiver is required")
	}
	if amountStr == "" {
		return errors.New("--amount is required")
	}
	if !common.IsHexAddress(ics20Address) {
		return fmt.Errorf("invalid --ics20 address %q", ics20Address)
	}
	if !common.IsHexAddress(erc20Address) {
		return fmt.Errorf("invalid --erc20 address %q", erc20Address)
	}

	amount, ok := new(big.Int).SetString(strings.TrimSpace(amountStr), 10)
	if !ok || amount.Sign() <= 0 {
		return fmt.Errorf("invalid --amount value %q", amountStr)
	}

	privateKeyHex = strings.TrimPrefix(privateKeyHex, "0x")
	privateKey, err := crypto.HexToECDSA(privateKeyHex)
	if err != nil {
		return fmt.Errorf("invalid --private-key: %w", err)
	}

	ethClient, err := ethclient.Dial(ethRPC)
	if err != nil {
		return fmt.Errorf("failed to connect to Ethereum RPC: %w", err)
	}
	defer ethClient.Close()

	ics20Addr := common.HexToAddress(ics20Address)
	erc20Addr := common.HexToAddress(erc20Address)

	ics20Contract, err := ics20transfer.NewContract(ics20Addr, ethClient)
	if err != nil {
		return fmt.Errorf("failed to bind ICS20Transfer contract: %w", err)
	}

	erc20Contract, err := erc20.NewContract(erc20Addr, ethClient)
	if err != nil {
		return fmt.Errorf("failed to bind ERC20 contract: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	approveOpts, err := ethereum.GetTransactOpts(ctx, ethClient, privateKey)
	if err != nil {
		return fmt.Errorf("failed to create tx opts for approval: %w", err)
	}

	approveTx, err := erc20Contract.Approve(approveOpts, ics20Addr, amount)
	if err != nil {
		return fmt.Errorf("erc20 approve failed: %w", err)
	}

	approveReceipt, err := ethereum.GetTxReciept(ctx, ethClient, approveTx.Hash())
	if err != nil {
		return fmt.Errorf("failed while waiting for approval tx receipt: %w", err)
	}
	if approveReceipt.Status != ethtypes.ReceiptStatusSuccessful {
		return fmt.Errorf("approval tx failed on-chain with status %d (tx=%s)", approveReceipt.Status, approveTx.Hash().Hex())
	}

	sendOpts, err := ethereum.GetTransactOpts(ctx, ethClient, privateKey)
	if err != nil {
		return fmt.Errorf("failed to create tx opts for sendTransfer: %w", err)
	}

	timeout := uint64(time.Now().Add(time.Duration(timeoutSeconds) * time.Second).Unix())
	msg := ics20transfer.IICS20TransferMsgsSendTransferMsg{
		Denom:            erc20Addr,
		Amount:           amount,
		Receiver:         receiver,
		SourceClient:     sourceClientID,
		DestPort:         "",
		TimeoutTimestamp: timeout,
		Memo:             memo,
	}

	sendTx, err := ics20Contract.SendTransfer(sendOpts, msg)
	if err != nil {
		return fmt.Errorf("ics20 sendTransfer failed: %w", err)
	}

	sendReceipt, err := ethereum.GetTxReciept(ctx, ethClient, sendTx.Hash())
	if err != nil {
		return fmt.Errorf("failed while waiting for sendTransfer tx receipt: %w", err)
	}
	if sendReceipt.Status != ethtypes.ReceiptStatusSuccessful {
		return fmt.Errorf("sendTransfer tx failed on-chain with status %d (tx=%s)", sendReceipt.Status, sendTx.Hash().Hex())
	}

	chainID, err := ethClient.ChainID(ctx)
	if err != nil {
		return fmt.Errorf("failed to query ethereum chain id: %w", err)
	}

	from := crypto.PubkeyToAddress(privateKey.PublicKey)
	out := map[string]any{
		"approval_tx_hash": approveTx.Hash().Hex(),
		"tx_hash":          sendTx.Hash().Hex(),
		"source_tx_id":     sendTx.Hash().Hex(),
		"chain_id":         chainID.String(),
		"from":             from.Hex(),
		"receiver":         receiver,
		"source_client_id": sourceClientID,
		"amount":           amount.String(),
		"erc20":            erc20Addr.Hex(),
		"ics20":            ics20Addr.Hex(),
		"timeout":          timeout,
	}

	return writeJSON(out)
}

func runSendCosmosTransfer(args []string) error {
	fs := flag.NewFlagSet("send-cosmos-transfer", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	var cosmosGRPC string
	var chainID string
	var mnemonic string
	var fromName string
	var sourceClientID string
	var receiver string
	var denom string
	var amountStr string
	var memo string
	var gas uint64
	var fees string
	var timeoutSeconds uint64

	fs.StringVar(&cosmosGRPC, "cosmos-grpc", "", "Cosmos gRPC address (host:port)")
	fs.StringVar(&chainID, "chain-id", "", "Cosmos chain ID")
	fs.StringVar(&mnemonic, "mnemonic", "", "Mnemonic for the sender key")
	fs.StringVar(&fromName, "from-name", "sender", "Local key name in the in-memory keyring")
	fs.StringVar(&sourceClientID, "source-client-id", "", "Source client ID (typically cosmos-side client ID)")
	fs.StringVar(&receiver, "receiver", "", "Destination receiver address on Ethereum")
	fs.StringVar(&denom, "denom", "", "Source denom on Cosmos (e.g. stake)")
	fs.StringVar(&amountStr, "amount", "", "Transfer amount in base units (integer)")
	fs.StringVar(&memo, "memo", "", "Optional transfer memo")
	fs.Uint64Var(&gas, "gas", 200000, "Gas limit")
	fs.StringVar(&fees, "fees", "2000stake", "Fee coins, e.g. 2000stake")
	fs.Uint64Var(&timeoutSeconds, "timeout-seconds", 1800, "Timeout from now in seconds")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if cosmosGRPC == "" {
		return errors.New("--cosmos-grpc is required")
	}
	if chainID == "" {
		return errors.New("--chain-id is required")
	}
	if mnemonic == "" {
		return errors.New("--mnemonic is required")
	}
	if sourceClientID == "" {
		return errors.New("--source-client-id is required")
	}
	if receiver == "" {
		return errors.New("--receiver is required")
	}
	if denom == "" {
		return errors.New("--denom is required")
	}
	if amountStr == "" {
		return errors.New("--amount is required")
	}

	amount, ok := new(big.Int).SetString(strings.TrimSpace(amountStr), 10)
	if !ok || amount.Sign() <= 0 {
		return fmt.Errorf("invalid --amount value %q", amountStr)
	}

	if _, err := sdk.ParseCoinsNormalized(fees); err != nil {
		return fmt.Errorf("invalid --fees value: %w", err)
	}

	encCfg := chainconfig.SDKEncodingConfig()

	kr := keyring.NewInMemory(encCfg.Codec)
	if _, err := kr.NewAccount(fromName, mnemonic, "", sdk.GetConfig().GetFullBIP44Path(), hd.Secp256k1); err != nil {
		return fmt.Errorf("failed to create in-memory key: %w", err)
	}

	keyInfo, err := kr.Key(fromName)
	if err != nil {
		return fmt.Errorf("failed to load key %q: %w", fromName, err)
	}

	fromAddr, err := keyInfo.GetAddress()
	if err != nil {
		return fmt.Errorf("failed to derive address from key %q: %w", fromName, err)
	}

	grpcConn, err := grpc.NewClient(cosmosGRPC, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("failed to connect to Cosmos gRPC: %w", err)
	}
	defer grpcConn.Close()

	accountRetriever := authtypes.AccountRetriever{}
	clientCtx := client.Context{}.
		WithCodec(encCfg.Codec).
		WithInterfaceRegistry(encCfg.InterfaceRegistry).
		WithTxConfig(encCfg.TxConfig).
		WithGRPCClient(grpcConn).
		WithAccountRetriever(accountRetriever).
		WithChainID(chainID).
		WithFromName(fromName).
		WithFromAddress(fromAddr).
		WithKeyring(kr)

	accountNumber, sequence, err := accountRetriever.GetAccountNumberSequence(clientCtx, fromAddr)
	if err != nil {
		return fmt.Errorf("failed to query account number/sequence for %s: %w", fromAddr.String(), err)
	}

	timeout := uint64(time.Now().Add(time.Duration(timeoutSeconds) * time.Second).Unix())
	transferPayload := transfertypes.FungibleTokenPacketData{
		Denom:    denom,
		Amount:   amount.String(),
		Sender:   fromAddr.String(),
		Receiver: receiver,
		Memo:     memo,
	}

	encodedPayload, err := transfertypes.EncodeABIFungibleTokenPacketData(&transferPayload)
	if err != nil {
		return fmt.Errorf("failed to encode transfer payload: %w", err)
	}

	payload := channeltypesv2.Payload{
		SourcePort:      transfertypes.PortID,
		DestinationPort: transfertypes.PortID,
		Version:         transfertypes.V1,
		Encoding:        transfertypes.EncodingABI,
		Value:           encodedPayload,
	}

	msgSendPacket := &channeltypesv2.MsgSendPacket{
		SourceClient:     sourceClientID,
		TimeoutTimestamp: timeout,
		Payloads:         []channeltypesv2.Payload{payload},
		Signer:           fromAddr.String(),
	}

	txf := tx.Factory{}.
		WithTxConfig(encCfg.TxConfig).
		WithChainID(chainID).
		WithKeybase(kr).
		WithFromName(fromName).
		WithAccountRetriever(accountRetriever).
		WithGas(gas).
		WithFees(fees).
		WithSignMode(signing.SignMode_SIGN_MODE_DIRECT).
		WithAccountNumber(accountNumber).
		WithSequence(sequence)

	txBuilder, err := txf.BuildUnsignedTx(msgSendPacket)
	if err != nil {
		return fmt.Errorf("failed to build unsigned tx: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	if err := tx.Sign(ctx, txf, fromName, txBuilder, true); err != nil {
		return fmt.Errorf("failed to sign tx: %w", err)
	}

	txBz, err := encCfg.TxConfig.TxEncoder()(txBuilder.GetTx())
	if err != nil {
		return fmt.Errorf("failed to encode signed tx: %w", err)
	}

	txClient := sdktx.NewServiceClient(grpcConn)
	broadcastResp, err := txClient.BroadcastTx(ctx, &sdktx.BroadcastTxRequest{
		TxBytes: txBz,
		Mode:    sdktx.BroadcastMode_BROADCAST_MODE_SYNC,
	})
	if err != nil {
		return fmt.Errorf("failed to broadcast Cosmos tx: %w", err)
	}

	if broadcastResp.TxResponse == nil {
		return errors.New("broadcast response did not include tx response")
	}

	if broadcastResp.TxResponse.Code != 0 {
		return fmt.Errorf("cosmos tx failed code=%d tx_hash=%s raw_log=%s", broadcastResp.TxResponse.Code, broadcastResp.TxResponse.TxHash, broadcastResp.TxResponse.RawLog)
	}

	out := map[string]any{
		"tx_hash":          broadcastResp.TxResponse.TxHash,
		"source_tx_id":     broadcastResp.TxResponse.TxHash,
		"code":             broadcastResp.TxResponse.Code,
		"raw_log":          broadcastResp.TxResponse.RawLog,
		"gas_wanted":       broadcastResp.TxResponse.GasWanted,
		"gas_used":         broadcastResp.TxResponse.GasUsed,
		"from":             fromAddr.String(),
		"receiver":         receiver,
		"source_client_id": sourceClientID,
		"denom":            denom,
		"amount":           amount.String(),
		"timeout":          timeout,
	}

	return writeJSON(out)
}

func runRelayByTx(args []string) error {
	fs := flag.NewFlagSet("relay-by-tx", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	var relayerGRPC string
	var srcChain string
	var dstChain string
	var srcClientID string
	var dstClientID string

	var sourceTxIDs multiFlag
	var timeoutTxIDs multiFlag
	var srcPacketSequences multiFlag
	var dstPacketSequences multiFlag

	fs.StringVar(&relayerGRPC, "relayer-grpc", relayer.DefaultRelayerGRPCAddress(), "Relayer gRPC address (host:port)")
	fs.StringVar(&srcChain, "src-chain", "", "Source chain ID")
	fs.StringVar(&dstChain, "dst-chain", "", "Destination chain ID")
	fs.StringVar(&srcClientID, "src-client-id", "", "Source client ID")
	fs.StringVar(&dstClientID, "dst-client-id", "", "Destination client ID")
	fs.Var(&sourceTxIDs, "source-tx-id", "Source tx identifier (repeatable; 0x... or plain 64-char hex parsed as bytes, otherwise raw string bytes)")
	fs.Var(&timeoutTxIDs, "timeout-tx-id", "Timeout tx identifier (repeatable; 0x... or plain 64-char hex parsed as bytes, otherwise raw string bytes)")
	fs.Var(&srcPacketSequences, "src-packet-sequence", "Source packet sequence (repeatable)")
	fs.Var(&dstPacketSequences, "dst-packet-sequence", "Destination packet sequence (repeatable)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if srcChain == "" {
		return errors.New("--src-chain is required")
	}
	if dstChain == "" {
		return errors.New("--dst-chain is required")
	}
	if len(sourceTxIDs) == 0 && len(timeoutTxIDs) == 0 {
		return errors.New("at least one of --source-tx-id or --timeout-tx-id is required")
	}

	sourceTxIDBytes, err := parseTxIDList(sourceTxIDs)
	if err != nil {
		return fmt.Errorf("invalid --source-tx-id: %w", err)
	}

	timeoutTxIDBytes, err := parseTxIDList(timeoutTxIDs)
	if err != nil {
		return fmt.Errorf("invalid --timeout-tx-id: %w", err)
	}

	srcSeqs, err := parseUint64List(srcPacketSequences)
	if err != nil {
		return fmt.Errorf("invalid --src-packet-sequence: %w", err)
	}

	dstSeqs, err := parseUint64List(dstPacketSequences)
	if err != nil {
		return fmt.Errorf("invalid --dst-packet-sequence: %w", err)
	}

	client, err := relayer.GetGRPCClient(relayerGRPC)
	if err != nil {
		return fmt.Errorf("failed to create relayer gRPC client: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	resp, err := client.RelayByTx(ctx, &relayertypes.RelayByTxRequest{
		SrcChain:           srcChain,
		DstChain:           dstChain,
		SourceTxIds:        sourceTxIDBytes,
		TimeoutTxIds:       timeoutTxIDBytes,
		SrcClientId:        srcClientID,
		DstClientId:        dstClientID,
		SrcPacketSequences: srcSeqs,
		DstPacketSequences: dstSeqs,
	})
	if err != nil {
		return fmt.Errorf("RelayByTx RPC failed: %w", err)
	}

	out := map[string]any{
		"tx_hex":        "0x" + hex.EncodeToString(resp.Tx),
		"tx_len":        len(resp.Tx),
		"address":       resp.Address,
		"src_chain":     srcChain,
		"dst_chain":     dstChain,
		"src_client_id": srcClientID,
		"dst_client_id": dstClientID,
	}

	return writeJSON(out)
}

func runSubmitEthereum(args []string) error {
	fs := flag.NewFlagSet("submit-eth", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	var ethRPC string
	var privateKeyHex string
	var txHex string
	var toAddress string
	var gas uint64

	fs.StringVar(&ethRPC, "eth-rpc", "", "Ethereum RPC URL")
	fs.StringVar(&privateKeyHex, "private-key", "", "Hex private key for the submitter account (0x optional)")
	fs.StringVar(&txHex, "tx-hex", "", "Relayer tx bytes as hex (0x optional)")
	fs.StringVar(&toAddress, "to", "", "Destination contract address (use relayer response 'address' for ICS26 calls)")
	fs.Uint64Var(&gas, "gas", 15_000_000, "Gas limit")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if ethRPC == "" {
		return errors.New("--eth-rpc is required")
	}
	if privateKeyHex == "" {
		return errors.New("--private-key is required")
	}
	if txHex == "" {
		return errors.New("--tx-hex is required")
	}

	privateKeyHex = strings.TrimPrefix(privateKeyHex, "0x")
	privateKey, err := crypto.HexToECDSA(privateKeyHex)
	if err != nil {
		return fmt.Errorf("invalid --private-key: %w", err)
	}

	txBz, err := parseHexBytes(txHex)
	if err != nil {
		return fmt.Errorf("invalid --tx-hex: %w", err)
	}

	ethClient, err := ethclient.Dial(ethRPC)
	if err != nil {
		return fmt.Errorf("failed to connect to Ethereum RPC: %w", err)
	}
	defer ethClient.Close()

	var to *common.Address
	if toAddress != "" {
		if !common.IsHexAddress(toAddress) {
			return fmt.Errorf("invalid --to address %q", toAddress)
		}
		addr := common.HexToAddress(toAddress)
		to = &addr
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	txHash, err := ethereum.SendTx(ctx, ethClient, privateKey, to, big.NewInt(0), txBz, gas)
	if err != nil {
		return fmt.Errorf("failed to send Ethereum tx: %w", err)
	}

	receipt, err := ethereum.GetTxReciept(ctx, ethClient, txHash)
	if err != nil {
		return fmt.Errorf("failed while waiting for tx receipt: %w", err)
	}

	if receipt.Status != ethtypes.ReceiptStatusSuccessful {
		return fmt.Errorf("ethereum tx failed on-chain with status %d (tx=%s)", receipt.Status, txHash.Hex())
	}

	out := map[string]any{
		"tx_hash":      txHash.Hex(),
		"status":       receipt.Status,
		"block_number": receipt.BlockNumber.String(),
		"gas_used":     receipt.GasUsed,
		"to":           toAddress,
	}

	return writeJSON(out)
}

func runSubmitCosmos(args []string) error {
	fs := flag.NewFlagSet("submit-cosmos", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	var cosmosGRPC string
	var chainID string
	var mnemonic string
	var fromName string
	var txHex string
	var gas uint64
	var fees string

	fs.StringVar(&cosmosGRPC, "cosmos-grpc", "", "Cosmos gRPC address (host:port)")
	fs.StringVar(&chainID, "chain-id", "", "Cosmos chain ID")
	fs.StringVar(&mnemonic, "mnemonic", "", "Mnemonic for the submitter key")
	fs.StringVar(&fromName, "from-name", "relayer", "Local key name in the in-memory keyring")
	fs.StringVar(&txHex, "tx-hex", "", "Relayer tx body bytes as hex (0x optional)")
	fs.Uint64Var(&gas, "gas", 2_000_000, "Gas limit")
	fs.StringVar(&fees, "fees", "2000stake", "Fee coins, e.g. 2000stake")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if cosmosGRPC == "" {
		return errors.New("--cosmos-grpc is required")
	}
	if chainID == "" {
		return errors.New("--chain-id is required")
	}
	if mnemonic == "" {
		return errors.New("--mnemonic is required")
	}
	if txHex == "" {
		return errors.New("--tx-hex is required")
	}

	txBodyBz, err := parseHexBytes(txHex)
	if err != nil {
		return fmt.Errorf("invalid --tx-hex: %w", err)
	}

	encCfg := chainconfig.SDKEncodingConfig()

	msgs, err := unpackTxBodyMessages(txBodyBz, encCfg.InterfaceRegistry)
	if err != nil {
		return fmt.Errorf("failed to decode tx body bytes: %w", err)
	}

	if _, err := sdk.ParseCoinsNormalized(fees); err != nil {
		return fmt.Errorf("invalid --fees value: %w", err)
	}

	kr := keyring.NewInMemory(encCfg.Codec)
	if _, err := kr.NewAccount(fromName, mnemonic, "", sdk.GetConfig().GetFullBIP44Path(), hd.Secp256k1); err != nil {
		return fmt.Errorf("failed to create in-memory key: %w", err)
	}

	keyInfo, err := kr.Key(fromName)
	if err != nil {
		return fmt.Errorf("failed to load key %q: %w", fromName, err)
	}

	fromAddr, err := keyInfo.GetAddress()
	if err != nil {
		return fmt.Errorf("failed to derive address from key %q: %w", fromName, err)
	}

	grpcConn, err := grpc.NewClient(cosmosGRPC, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("failed to connect to Cosmos gRPC: %w", err)
	}
	defer grpcConn.Close()

	accountRetriever := authtypes.AccountRetriever{}
	clientCtx := client.Context{}.
		WithCodec(encCfg.Codec).
		WithInterfaceRegistry(encCfg.InterfaceRegistry).
		WithTxConfig(encCfg.TxConfig).
		WithGRPCClient(grpcConn).
		WithAccountRetriever(accountRetriever).
		WithChainID(chainID).
		WithFromName(fromName).
		WithFromAddress(fromAddr).
		WithKeyring(kr)

	accountNumber, sequence, err := accountRetriever.GetAccountNumberSequence(clientCtx, fromAddr)
	if err != nil {
		return fmt.Errorf("failed to query account number/sequence for %s: %w", fromAddr.String(), err)
	}

	txf := tx.Factory{}.
		WithTxConfig(encCfg.TxConfig).
		WithChainID(chainID).
		WithKeybase(kr).
		WithFromName(fromName).
		WithAccountRetriever(accountRetriever).
		WithGas(gas).
		WithFees(fees).
		WithSignMode(signing.SignMode_SIGN_MODE_DIRECT).
		WithAccountNumber(accountNumber).
		WithSequence(sequence)

	txBuilder, err := txf.BuildUnsignedTx(msgs...)
	if err != nil {
		return fmt.Errorf("failed to build unsigned tx: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	if err := tx.Sign(ctx, txf, fromName, txBuilder, true); err != nil {
		return fmt.Errorf("failed to sign tx: %w", err)
	}

	txBz, err := encCfg.TxConfig.TxEncoder()(txBuilder.GetTx())
	if err != nil {
		return fmt.Errorf("failed to encode signed tx: %w", err)
	}

	txClient := sdktx.NewServiceClient(grpcConn)
	broadcastResp, err := txClient.BroadcastTx(ctx, &sdktx.BroadcastTxRequest{
		TxBytes: txBz,
		Mode:    sdktx.BroadcastMode_BROADCAST_MODE_SYNC,
	})
	if err != nil {
		return fmt.Errorf("failed to broadcast Cosmos tx: %w", err)
	}

	if broadcastResp.TxResponse == nil {
		return errors.New("broadcast response did not include tx response")
	}

	if broadcastResp.TxResponse.Code != 0 {
		return fmt.Errorf("cosmos tx failed code=%d tx_hash=%s raw_log=%s", broadcastResp.TxResponse.Code, broadcastResp.TxResponse.TxHash, broadcastResp.TxResponse.RawLog)
	}

	out := map[string]any{
		"tx_hash":    broadcastResp.TxResponse.TxHash,
		"code":       broadcastResp.TxResponse.Code,
		"raw_log":    broadcastResp.TxResponse.RawLog,
		"gas_wanted": broadcastResp.TxResponse.GasWanted,
		"gas_used":   broadcastResp.TxResponse.GasUsed,
		"from":       fromAddr.String(),
	}

	return writeJSON(out)
}

func parseHexBytes(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "0x")
	s = strings.TrimPrefix(s, "0X")
	if s == "" {
		return nil, errors.New("empty hex string")
	}
	if len(s)%2 != 0 {
		s = "0" + s
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, err
	}
	return b, nil
}

func parseTxIDList(values []string) ([][]byte, error) {
	out := make([][]byte, 0, len(values))
	for _, v := range values {
		b, err := parseTxID(v)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

func parseTxID(v string) ([]byte, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, errors.New("empty tx id")
	}

	if strings.HasPrefix(v, "0x") || strings.HasPrefix(v, "0X") {
		return parseHexBytes(v)
	}

	// Cosmos tx hashes are commonly passed as 64-char hex strings without 0x.
	// Decode them into canonical 32-byte hashes so relayer backends expecting
	// fixed-size hashes do not receive raw ASCII bytes.
	if len(v) == 64 && isHexString(v) {
		return parseHexBytes(v)
	}

	return []byte(v), nil
}

func isHexString(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}

	return true
}

func parseUint64List(values []string) ([]uint64, error) {
	out := make([]uint64, 0, len(values))
	for _, v := range values {
		n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func unpackTxBodyMessages(txBodyBz []byte, registry codectypes.InterfaceRegistry) ([]sdk.Msg, error) {
	var txBody sdktx.TxBody
	if err := proto.Unmarshal(txBodyBz, &txBody); err != nil {
		return nil, err
	}

	msgs := make([]sdk.Msg, 0, len(txBody.Messages))
	for i, msgAny := range txBody.Messages {
		var sdkMsg sdk.Msg
		if err := registry.UnpackAny(msgAny, &sdkMsg); err != nil {
			return nil, fmt.Errorf("failed to unpack tx message %d (%s): %w", i, msgAny.GetTypeUrl(), err)
		}
		msgs = append(msgs, sdkMsg)
	}

	if len(msgs) == 0 {
		return nil, errors.New("tx body contains zero messages")
	}

	return msgs, nil
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
