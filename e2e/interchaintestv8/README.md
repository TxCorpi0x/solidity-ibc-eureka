# End to End Testing Suite with Interchaintest

The e2e tests are built using the [interchaintest](https://github.com/cosmos/interchaintest) library. It runs multiple docker container validators, and lets you test IBC enabled smart contracts.

These end to end tests are designed to run in the CI, but you can also run them locally.

## Running the tests locally

### Prerequisites

In the repo root:

```shell
cp .env.example .env
just install-relayer && just install-operator
```

### Run tests

To run the tests locally, run the following commands from the repo root:

```shell
# Run the following where `$TEST_NAME` is one of the test names of the `$TEST_SUITE_FN`:
just test-e2e $TEST_SUITE_FN/$TEST_NAME

# For example, to run the `TestDeploy` test, you would run:
just test-e2e TestWithIbcEurekaTestSuite/Test_Deploy

# Alternatively:
just test-e2e-eureka Test_Deploy
```

## Fast Local Eureka Demo (Shell-First)

This flow is optimized for local demo speed and presenter clarity:

- Ethereum testnet: Anvil
- Ethereum light client on Cosmos: dummy
- Cosmos light client on Ethereum: SP1
- SP1 prover: mock

From the repo root, run:

```shell
# 1) Deploy + wire clients + verify relayer module info in both directions
just demo-eureka-deploy

# 2) Demo Ethereum -> Cosmos -> Ethereum transfer flow
just demo-eureka-eth-to-cosmos

# 3) Demo Cosmos -> Ethereum -> Cosmos transfer flow
just demo-eureka-cosmos-to-eth
```

Or run everything in sequence:

```shell
just demo-eureka-all
```

### Deployment walkthrough (`just demo-eureka-deploy`)

The deploy command runs `Test_Deploy` with fast-local settings (`ETH_TESTNET_TYPE=anvil`, `ETH_LC_ON_COSMOS=dummy`, `COSMOS_LC_ON_ETH=sp1`, `SP1_PROVER=mock`).

1. Environment and accounts are prepared.
The suite creates and funds the operator accounts used in the demo: deployer, user accounts, and relayer submitter accounts on both chains.

2. Ethereum contracts are deployed.
Forge deploys `ICS26Router`, `ICS20Transfer`, and `ERC20`, then the test binds contract clients for verification and later transfer calls. GMP/IFT test suites additionally deploy `ICS27GMP` (and its `ICS27Account` beacon) plus the IFT contracts used in those flows.

3. Relayer process is configured and started.
The relayer config is generated for both directions (`eth->cosmos` and `cosmos->eth`) and the relayer gRPC API is started.

4. Light clients are created on destination chains.
For Cosmos->Ethereum, the Ethereum-side client is deployed (`SP1ICS07Tendermint` in fast-local mode, or attestor client in attestor mode). For Ethereum->Cosmos, the Cosmos-side Ethereum light client is created according to `ETH_LC_ON_COSMOS` mode: `full` stores the Wasm Ethereum light client and verifies real Ethereum beacon-chain proofs, so it needs a PoS Ethereum testnet plus the Wasm light-client binary; `attestor-native` is the attestation model in this repo, and it uses the native attestor-based client, so it needs the attestor Docker services/endpoints and quorum signatures instead of a Wasm proof path. The `dummy` mode uses the `cw_dummy_light_client.wasm.gz` placeholder and does not validate Ethereum proofs (effectively accepts proofs), so it is only for local Anvil demos.

5. Counterparties are wired and source funding is finalized.
The Ethereum router client/counterparty is registered, Cosmos counterparty metadata is registered, and initial ERC20 user funding is verified.

6. Deployment readiness is validated.
The suite verifies client/router state and relayer info in both directions and emits deploy checkpoints like `[demo][deploy][relayer_info]`.

### Runtime components and responsibilities

| Component | Runs where | Responsibility |
| --- | --- | --- |
| Test runner (`go test` suite) | Host machine | Orchestrates setup, deployment, relayer startup, client wiring, and checks. |
| Anvil (Ethereum chain) | Local process/container | Executes Ethereum contracts, holds ERC20 balances, and processes Ethereum relay submits. |
| simd (Cosmos chain) | Local process/container | Executes Cosmos transactions and stores/verifies Cosmos-side IBC client/counterparty state. |
| Relayer service (`relayer` + gRPC) | Host process | Builds relay tx payloads/proofs from source txs and serves `RelayByTx`, `CreateClient`, `Info`. |
| `ICS26Router` | Ethereum contract | Core IBC router for relay submits on Ethereum; verifies packet/ack proofs with the configured Ethereum-side light client, tracks commitments/receipts, and dispatches app callbacks. |
| `ICS20Transfer` | Ethereum contract | ICS20 app on Ethereum; handles send/recv/ack for fungible token packets, coordinates escrow and representation-token behavior, calls `ICS26Router.sendPacket` for outbound sends, and creates BeaconProxy instances for per-client escrow and per-denom `IBCERC20` tokens. |
| `ICS27GMP` | Ethereum contract | GMP app on Ethereum: builds GMP packets via `ICS26Router.sendPacket`, derives deterministic `ICS27Account` proxies per `(clientId, sender, salt)`, executes target calls on receive, and routes ack/timeout callbacks to the sender. |
| `ICS27Account` | Ethereum contract instance (BeaconProxy-generated) | Deterministic execution account controlled by `ICS27GMP`; used to call target contracts and optionally hold value during GMP flows. |
| IFT contracts (e.g., `IFTAccessManaged`, `IFTOwnable`) | Ethereum contract | Issuer-controlled ERC20s that bridge via GMP instead of ICS20: burn on send, request counterparty mint via `ICS27GMP`, and finalize/refund on ack/timeout callbacks. |
| `ERC20` | Ethereum contract | Source asset in demo transfers; balances move from user accounts into per-client escrow when sending from Ethereum. |
| Escrow beacon (`ICS20Transfer.getEscrowBeacon()`) | Ethereum contract (`UpgradeableBeacon`) | Beacon contract used by `ICS20Transfer` to generate escrow BeaconProxy instances; points to escrow logic implementation. |
| IBCERC20 beacon (`ICS20Transfer.getIBCERC20Beacon()`) | Ethereum contract (`UpgradeableBeacon`) | Beacon contract used by `ICS20Transfer` to generate `IBCERC20` BeaconProxy instances; points to `IBCERC20` logic implementation. |
| Escrow contract (`ICS20Transfer.getEscrow(clientId)`) | Ethereum contract instance (BeaconProxy-generated `Escrow`) | Per-client vault contract instance generated by `ICS20Transfer`; locks source tokens while packets are in flight and only releases/refunds through verified receive/ack/timeout paths. |
| IBC representation token (`ICS20Transfer.ibcERC20Contract(denomPath)`) | Ethereum contract instance (BeaconProxy-generated `IBCERC20`) | Dynamically generated non-native token contract on Ethereum; minted/burned by `ICS20Transfer` for cross-chain accounting. |
| Ethereum-side Cosmos light client (`SP1ICS07Tendermint` or `AttestationLightClient`) | Ethereum contract | Verifies Cosmos-origin data for Cosmos->Ethereum relay execution: SP1 verifies zk-based Tendermint proofs, while Attestation verifies m-of-n attestor signatures. |
| Cosmos-side Ethereum light client (dummy/full/attestor-native) | Cosmos IBC client state/module (not an Ethereum contract) | `full` uses the Wasm Ethereum light client on Cosmos and verifies real beacon-chain proofs from a PoS Ethereum testnet; it needs the Wasm light-client binary. `attestor-native` is the attestation model in this repo and uses the native attestor-based client; it needs the attestor Docker services/endpoints and quorum signatures instead of a Wasm proof path. `dummy` uses the `cw_dummy_light_client.wasm.gz` placeholder and bypasses proof verification (effectively accepts proofs), so it is only for fast-local demos. |
| User accounts (`ETH_USER_*`, `COSMOS_USER_*`) | Both chains | Initiate transfer packets and hold user balances/vouchers. |
| Submitter accounts (`ETH_SUBMITTER_*`, `COSMOS_SUBMITTER_*`) | Both chains | Sign and broadcast relayer-built txs, paying gas/fees for relay submission steps. |

### Light-client references

- **Attestation model**: [contracts/light-clients/attestation/IBC_ATTESTOR_DESIGN.md](contracts/light-clients/attestation/IBC_ATTESTOR_DESIGN.md) (Solidity attestor light client design), [docs/adr/solana-attestation-light-client.md](docs/adr/solana-attestation-light-client.md) (architecture and flow), [cosmos/ibc-attestor](https://github.com/cosmos/ibc-attestor) (attestor services).
- **Full Ethereum light client (Cosmos-side)**: [programs/cw-ics08-wasm-eth/README.md](programs/cw-ics08-wasm-eth/README.md) (CosmWasm wrapper), [packages/ethereum/light-client/README.md](packages/ethereum/light-client/README.md) (core verification logic), [ibc-go 08-wasm wrapper](https://github.com/cosmos/ibc-go/tree/main/modules/light-clients/08-wasm), [Ethereum Light Client Sync Protocol](https://github.com/ethereum/consensus-specs/blob/dev/specs/altair/light-client/sync-protocol.md).

For manual operations, `just demo-eureka-bootstrap` runs the same stack and keeps it alive, then prints copy/paste env values (`[demo][manual_bootstrap][env_begin] ... [env_end]`) for terminal-driven relay commands.

### GMP and IFT flow (Ethereum)

These flows are used by GMP/IFT test suites, not the default ICS20 demo.

**GMP send/receive path**

1. Sender (dApp or contract) calls `ICS27GMP.sendCall` with `receiver`, `payload`, and `(clientId, salt)` to build a GMP packet and send it via `ICS26Router`.
2. Destination `ICS27GMP.onRecvPacket` validates version/port/encoding, derives `AccountIdentifier(clientId, sender, salt)`, creates or reuses the deterministic `ICS27Account`, and executes the target call; it returns an acknowledgement with the call result.
3. Source `ICS27GMP.onAcknowledgementPacket` or `onTimeoutPacket` routes callbacks to the original sender for finalization or refund handling.

**IFT send/receive path**

1. `IFT.iftTransfer` burns tokens on the source chain and uses `ICS27GMP` to send a mint call to the counterparty IFT; it tracks a pending transfer keyed by `(clientId, sequence)`.
2. Destination `ICS27GMP` executes `iftMint` through the `ICS27Account`, minting the IFT representation token on receipt.
3. Acknowledgement/timeout callbacks clear the pending transfer and drive finalization or refund logic on the source chain.

### What to show to your team

The transfer tests emit structured demo checkpoints in logs using `[demo]` prefixes. Focus on these stages:

1. Deploy readiness: relayer info checks for both directions.

1. Send packet on source chain: transaction hash, packet sequence, and source/destination client identifiers.

1. Receive packet on destination chain: relay submission transaction hash and write acknowledgement event checkpoint.

1. Acknowledge packet on source chain: acknowledgement relay transaction hash and ack packet event checkpoint.

1. Balance deltas: source balance decreases on send, destination balance increases on receive, and balances settle correctly after acknowledgement/roundtrip.

### Optional log filtering

To reduce noise while presenting:

```shell
just demo-eureka-eth-to-cosmos | tee /tmp/eureka-eth-cosmos.log
grep "\[demo\]" /tmp/eureka-eth-cosmos.log
```

### Production readiness (IBC v2 technical requirements)

Use this as a technical checklist when the Cosmos appchain and Ethereum nodes are already running and you want to send Cosmos bank-module tokens to Ethereum.

- **Networks and RPC access**: Cosmos appchain full nodes with RPC and gRPC; Ethereum execution RPC. If using `ETH_LC_ON_COSMOS=full`, also provide a beacon API for proof verification.
- **Light-client modes**:
  - `ETH_LC_ON_COSMOS=full`: store the Wasm Ethereum light client on Cosmos and verify beacon-chain proofs.
  - `ETH_LC_ON_COSMOS=attestor-native`: use the native attestor-based client on Cosmos with attestor endpoints and quorum signatures.
  - `ETH_LC_ON_COSMOS=dummy`: only for local demos; bypasses verification.
- **Ethereum contracts to deploy** (destination chain for Cosmos->Ethereum): `ICS26Router`, `ICS20Transfer`, escrow/IBCERC20 beacons (for representation tokens), and the Cosmos light client on Ethereum (`SP1ICS07Tendermint` for SP1 or `AttestationLightClient` for attestor mode).
- **Cosmos-side light client** (source chain): store and instantiate the Ethereum light client that will verify acknowledgements coming back from Ethereum (Wasm for `full`, native attestor client for `attestor-native`).
- **IBC client/counterparty wiring**: create clients on both sides, register counterparties, and ensure Merkle prefixes match the selected light-client mode.
- **Relayer and proof path**: run the relayer gRPC service and submitter accounts; for SP1 mode provide the prover service; for attestor mode provide attestor services/endpoints and quorum configuration.
- **Token mapping**: define the Cosmos source denom and expected IBC denom path (`transfer/<eth_client_id>/<denom>`). On Ethereum, the `ICS20Transfer` contract mints the corresponding `IBCERC20` representation token on receive.
- **Timeout/ack parameters**: set production timeout windows and confirmation settings so ack and timeout behavior matches your chain finality assumptions.

## Manual Relay Helper (Terminal-Only)

When you want to keep components running and trigger relay/broadcast steps manually,
use the helper CLI:

### Start and hold local stack first (required)

Run this in terminal 1 and keep it running:

```shell
just demo-eureka-bootstrap
```

Real scenario:

- Actor/workflow: infrastructure/operator automation starts chains, relayer, and supporting services.
- Offchain interaction: orchestration tooling manages service startup and health checks.

Wait until you see:

- `[demo][manual_bootstrap][ready] ...`
- `[demo][manual_bootstrap][clients] ...`
- `[demo][manual_bootstrap][contracts] ...`
- `[demo][manual_bootstrap][eth_user] ...`
- `[demo][manual_bootstrap][cosmos_user] ...`

Those lines print the exact chain IDs, client IDs, endpoints, contract addresses, and
local test credentials needed for manual first-transfer and relay commands.
Use Ctrl+C in terminal 1 when you are done with manual relay.

Then run manual relay commands in terminal 2.

```shell
# from repo root
just demo-eureka-manual-relay help
```

Real scenario:

- Actor/workflow: this helper is primarily for local debugging/demo rather than direct production operations.
- Offchain interaction: N/A.

Or directly:

```shell
cd e2e/interchaintestv8
go run ./cmd/manual_relay help
```

The helper provides five subcommands:

- `relay-by-tx`: call relayer `RelayByTx` and return tx bytes as hex
- `send-eth-transfer`: trigger the first ICS20 transfer packet on Ethereum
- `send-cosmos-transfer`: trigger the first ICS20 transfer packet on Cosmos
- `submit-cosmos`: decode/sign/broadcast relayer tx-body bytes to Cosmos
- `submit-eth`: submit relayer tx bytes to Ethereum

### Inputs and conventions

- For Ethereum tx IDs: pass `--source-tx-id 0x...`
- For Cosmos tx IDs: pass `--source-tx-id <txhash-string>` (64-char hex is accepted with or without `0x`)
- `relay-by-tx` outputs JSON (`tx_hex`, `address`) so you can pipe through `jq`

### Shared environment

```shell
RELAYER_GRPC=127.0.0.1:3000
COSMOS_GRPC=127.0.0.1:9090
COSMOS_CHAIN_ID=simd-1
ETH_RPC=http://127.0.0.1:8545

ETH_CHAIN_ID=<eth_chain_id_string>
ETH_CLIENT_ID=<client_id_on_ethereum>
COSMOS_CLIENT_ID=<client_id_on_cosmos>

ICS20_ADDRESS=<ics20_transfer_contract_address>
ERC20_ADDRESS=<erc20_contract_address>
ICS26_ADDRESS=<ics26_router_contract_address>

ETH_USER_ADDRESS=<eth_sender_address>
ETH_USER_PRIVATE_KEY=<eth_sender_private_key_hex>
COSMOS_USER_ADDRESS=<cosmos_sender_address>
COSMOS_USER_MNEMONIC="<cosmos_sender_mnemonic_words>"

ETH_SUBMITTER_ADDRESS=<eth_submitter_address>
ETH_SUBMITTER_PRIVATE_KEY=<eth_submitter_private_key_hex>
COSMOS_SUBMITTER_ADDRESS=<cosmos_submitter_address>
COSMOS_SUBMITTER_MNEMONIC="<cosmos_submitter_mnemonic_words>"
```

### Submitter accounts

- What they are: operator-side accounts used by relay submit steps, not the user transfer accounts.
- What they do: sign and broadcast relay-built transactions in `submit-eth` and `submit-cosmos`, and pay chain gas/fees for those submissions.
- Why this separation matters: keeps user credentials separate from relayer operations and makes fee accounting/debugging clearer.

### Full flow: Ethereum -> Cosmos -> Ethereum

Use this when the original packet send happened on Ethereum and you want to manually
execute both the receive on Cosmos and the acknowledgement back on Ethereum.

Note: `Transaction handling chain` means the chain where the transaction is executed.
For `relay-by-tx` build steps, it means the target chain where the generated relay
transaction must be submitted in the next step.

**Step 1: Trigger Ethereum -> Cosmos send packet.**

Real scenario:

- Actor/workflow: user wallet/dApp backend (application-side sender) signs and broadcasts via Ethereum RPC.
- Offchain interaction: wallet/backend signing stack and Ethereum RPC provider.
- ZKP/verification flow: none at this step; no relayer/prover interaction yet.
Transaction handling chain: Ethereum (this command submits the transaction on Ethereum).

```shell
just demo-eureka-manual-relay send-eth-transfer \
  --eth-rpc "$ETH_RPC" \
  --private-key "$ETH_USER_PRIVATE_KEY" \
  --ics20 "$ICS20_ADDRESS" \
  --erc20 "$ERC20_ADDRESS" \
  --source-client-id "$ETH_CLIENT_ID" \
  --receiver "$COSMOS_USER_ADDRESS" \
  --amount 1000000000 \
  > /tmp/eth_send.json
cat /tmp/eth_send.json
ETH_SEND_TX=$(jq -r '.source_tx_id' /tmp/eth_send.json)
```

Step inputs (non-RPC):

- `ETH_USER_PRIVATE_KEY`: private key for the Ethereum user account printed in bootstrap logs.
- `ICS20_ADDRESS`: deployed Ethereum `ICS20Transfer` contract address from bootstrap env.
- `ERC20_ADDRESS`: source ERC20 contract address from bootstrap env.
- `ETH_CLIENT_ID`: Ethereum-side IBC client id (used to route/send on the correct path) from bootstrap env.
- `COSMOS_USER_ADDRESS`: Cosmos receiver address from bootstrap env.
- `ETH_SEND_TX`: output of this step (`/tmp/eth_send.json`), used in step 2.

Balance check after this step:

Balance-check inputs (non-RPC):

- `ESCROW_ADDRESS`: derived from `ICS20_ADDRESS + ETH_CLIENT_ID` via `getEscrow`; do not enter manually. This is the vault that should receive the sender's transferred amount after step 1, proving tokens were locked for IBC handling.

```shell
# Expect sender to decrease and escrow to increase by transfer amount.
cast call "$ERC20_ADDRESS" "balanceOf(address)(uint256)" "$ETH_USER_ADDRESS" --rpc-url "$ETH_RPC"

ESCROW_ADDRESS=$(cast call "$ICS20_ADDRESS" "getEscrow(string)(address)" "$ETH_CLIENT_ID" --rpc-url "$ETH_RPC")
cast call "$ERC20_ADDRESS" "balanceOf(address)(uint256)" "$ESCROW_ADDRESS" --rpc-url "$ETH_RPC"
```

**Step 2: Build receive relay tx for Cosmos from the Ethereum send tx hash.**

Real scenario:

- Actor/workflow: relayer service observes source tx, fetches source-chain data/proofs, and builds destination relay tx bytes.
- Offchain interaction: relayer backend plus proof/attestation providers depending on light-client mode.
- ZKP/verification flow: relayer prepares Ethereum proof data for Cosmos-side packet-receive verification; enforcement occurs when submitted on Cosmos in step 3.
- Fast-local demo: with `ETH_LC_ON_COSMOS=dummy`, this is not a real Ethereum-proof verification path.
Transaction handling chain: Cosmos (target chain for generated relay tx; submit in step 3).

```shell
# Use ETH_SEND_TX from step 1 above, or set a known tx hash directly.
ETH_SEND_TX=${ETH_SEND_TX:-0x<ethereum_send_tx_hash>}

just demo-eureka-manual-relay relay-by-tx \
  --relayer-grpc "$RELAYER_GRPC" \
  --src-chain "$ETH_CHAIN_ID" \
  --dst-chain "$COSMOS_CHAIN_ID" \
  --source-tx-id "$ETH_SEND_TX" \
  --src-client-id "$ETH_CLIENT_ID" \
  --dst-client-id "$COSMOS_CLIENT_ID" \
  > /tmp/eth_to_cosmos_recv.json
cat /tmp/eth_to_cosmos_recv.json
COSMOS_RELAY_TX_HEX=$(jq -r '.tx_hex' /tmp/eth_to_cosmos_recv.json)
```

Step inputs (non-RPC):

- `ETH_SEND_TX`: Ethereum send tx hash from step 1.
- `ETH_CHAIN_ID` and `COSMOS_CHAIN_ID`: chain id strings from bootstrap env.
- `ETH_CLIENT_ID` and `COSMOS_CLIENT_ID`: source/destination IBC client ids from bootstrap env.
- `COSMOS_RELAY_TX_HEX`: output of this step (`/tmp/eth_to_cosmos_recv.json`), used in step 3.

**Step 3: Submit receive relay tx on Cosmos.**

Real scenario:

- Actor/workflow: relayer submitter service signs and broadcasts to Cosmos.
- Offchain interaction: relayer tx-submitter integrated with Cosmos node/RPC infrastructure.
- ZKP/verification flow: Cosmos enforces destination-chain receive verification by checking Ethereum-origin proof with the configured Ethereum light client (`full` or `attestor-native`).
- Fast-local demo: `dummy` mode bypasses this real verification path.
Transaction handling chain: Cosmos (this command submits the transaction on Cosmos).

```shell
just demo-eureka-manual-relay submit-cosmos \
  --cosmos-grpc "$COSMOS_GRPC" \
  --chain-id "$COSMOS_CHAIN_ID" \
  --mnemonic \""$COSMOS_SUBMITTER_MNEMONIC"\" \
  --from-name relayer \
  --fees 2000stake \
  --gas 2000000 \
  --tx-hex "$COSMOS_RELAY_TX_HEX" \
  > /tmp/eth_to_cosmos_recv_submit.json
cat /tmp/eth_to_cosmos_recv_submit.json
COSMOS_RECV_TXHASH=$(jq -r '.tx_hash' /tmp/eth_to_cosmos_recv_submit.json)
```

Step inputs (non-RPC):

- `COSMOS_SUBMITTER_MNEMONIC`: mnemonic for the relayer submitter account from bootstrap logs.
- `COSMOS_RELAY_TX_HEX`: relay tx bytes generated in step 2.
- `COSMOS_RECV_TXHASH`: output of this step (`/tmp/eth_to_cosmos_recv_submit.json`), used in step 4.
- `--fees` and `--gas`: local submit parameters; increase if Cosmos tx simulation fails.

Failure behavior at this step:

- If this submit succeeds, destination delivery is immediate (Cosmos receiver can see vouchers before source acknowledgement is relayed).
- If the receive path produces an error acknowledgement, continue with steps 4 and 5; source-chain refund is applied when that error acknowledgement is submitted back on source.
- If this tx fails before acknowledgement is written (for example, proof/gas failure), fix and re-run step 3, then continue.

Balance check after this step:

```shell
# Expect bridged IBC voucher balance on Cosmos receiver.
grpcurl -plaintext \
  -d "{\"address\":\"$COSMOS_USER_ADDRESS\"}" \
  "$COSMOS_GRPC" cosmos.bank.v1beta1.Query/AllBalances | jq '.balances'

# Optional: only IBC denoms
grpcurl -plaintext \
  -d "{\"address\":\"$COSMOS_USER_ADDRESS\"}" \
  "$COSMOS_GRPC" cosmos.bank.v1beta1.Query/AllBalances | jq -r '.balances[] | select(.denom | startswith("ibc/")) | "\(.denom) \(.amount)"'
```

**Step 4: Build acknowledgement relay tx for Ethereum from the Cosmos receive tx hash.**

Real scenario:

- Actor/workflow: relayer service builds acknowledgement relay payload for Ethereum and, for SP1 mode, requests prover output.
- Offchain interaction: relayer backend plus SP1 prover service when enabled.
- ZKP/verification flow: proof material is produced here for Ethereum-side verification in step 5.
- Fast-local demo: prover generation is typically mocked (`SP1_PROVER=mock`).
Transaction handling chain: Ethereum (target chain for generated relay tx; submit in step 5).

```shell
just demo-eureka-manual-relay relay-by-tx \
  --relayer-grpc "$RELAYER_GRPC" \
  --src-chain "$COSMOS_CHAIN_ID" \
  --dst-chain "$ETH_CHAIN_ID" \
  --source-tx-id "$COSMOS_RECV_TXHASH" \
  --src-client-id "$COSMOS_CLIENT_ID" \
  --dst-client-id "$ETH_CLIENT_ID" \
  > /tmp/eth_to_cosmos_ack.json
cat /tmp/eth_to_cosmos_ack.json
ETH_ACK_TX_HEX=$(jq -r '.tx_hex' /tmp/eth_to_cosmos_ack.json)
ETH_TO=$(jq -r '.address' /tmp/eth_to_cosmos_ack.json)
```

Step inputs (non-RPC):

- `COSMOS_RECV_TXHASH`: Cosmos receive tx hash from step 3.
- `COSMOS_CHAIN_ID` and `ETH_CHAIN_ID`: source/destination chain ids from bootstrap env.
- `COSMOS_CLIENT_ID` and `ETH_CLIENT_ID`: source/destination IBC client ids from bootstrap env.
- `ETH_ACK_TX_HEX`: output tx bytes for step 5 submit.
- `ETH_TO`: Ethereum contract target for the relayer calldata (the `to` field of the raw tx). In these ICS20 flows this is typically `ICS26_ADDRESS` (`ICS26Router`) on the destination Ethereum chain. It is returned by `relay-by-tx` as `.address`; pass it unchanged to `submit-eth --to`.

**Step 5: Submit acknowledgement relay tx on Ethereum.**

Real scenario:

- Actor/workflow: relayer submitter service signs and submits the transaction to Ethereum.
- Offchain interaction: relayer tx-manager and Ethereum RPC provider.
- ZKP/verification flow: Ethereum verifies Cosmos-origin proof via SP1 Tendermint light-client path (`COSMOS_LC_ON_ETH=sp1`), with relayer/prover as proof creator and Ethereum on-chain light client as verifier.
- Fast-local demo: proof generation may be mocked.
Transaction handling chain: Ethereum (this command submits the transaction on Ethereum).

```shell
just demo-eureka-manual-relay submit-eth \
  --eth-rpc "$ETH_RPC" \
  --private-key "$ETH_SUBMITTER_PRIVATE_KEY" \
  --to "$ETH_TO" \
  --gas 15000000 \
  --tx-hex "$ETH_ACK_TX_HEX" \
  > /tmp/eth_to_cosmos_ack_submit.json
cat /tmp/eth_to_cosmos_ack_submit.json
```

Step inputs (non-RPC):

- `ETH_SUBMITTER_PRIVATE_KEY`: key of Ethereum submitter account from bootstrap logs.
- `ETH_TO`: Ethereum contract target for the relayer calldata (the `to` field of the raw tx). In these ICS20 flows this is typically `ICS26_ADDRESS` (`ICS26Router`) on the destination Ethereum chain. It is returned by `relay-by-tx` as `.address`; pass it unchanged to `submit-eth --to`.
- `ETH_ACK_TX_HEX`: acknowledgement relay tx bytes from step 4 output.
- `--gas`: submit gas limit on Ethereum for this relay payload.

Failure behavior at this step:

- Success acknowledgement: transfer is finalized and source escrow remains locked as backing for the destination voucher position.
- Error acknowledgement: source-chain refund is executed in this step, moving funds from escrow back to the original sender.
- Rollback semantics: there is no destination-side rollback after a successful receive; the only rollback path is a source-chain refund triggered by error acknowledgement or timeout.
- If the relayer stops/crashes before submitting acknowledgement, the bridge stays pending: destination delivery (if already received) remains visible, but source-chain finalization/refund does not progress until step 5 is submitted.
- If step 5 submit fails or is skipped, source-chain finalization/refund does not happen yet; re-run step 5.
- Timeout refund is only valid when destination never wrote a packet receipt. After a successful destination receive, timeout is not the fallback path.

Balance check after this step:

Balance-check inputs (non-RPC):

- `ESCROW_ADDRESS`: derived from `ICS20_ADDRESS + ETH_CLIENT_ID` (or reused if already set). It tracks the amount of source tokens currently locked on Ethereum for this client path; checking it helps detect accounting/relay issues.
- `ETH_SUBMITTER_ADDRESS`: exported directly by bootstrap env block alongside submitter private key.
- `COSMOS_SUBMITTER_ADDRESS`: exported directly by bootstrap env block alongside submitter mnemonic.

```shell
# Success ack: sender stays debited and escrow remains locked.
# Error ack: sender is refunded and escrow decreases accordingly.
cast call "$ERC20_ADDRESS" "balanceOf(address)(uint256)" "$ETH_USER_ADDRESS" --rpc-url "$ETH_RPC"

ESCROW_ADDRESS=${ESCROW_ADDRESS:-$(cast call "$ICS20_ADDRESS" "getEscrow(string)(address)" "$ETH_CLIENT_ID" --rpc-url "$ETH_RPC")}
cast call "$ERC20_ADDRESS" "balanceOf(address)(uint256)" "$ESCROW_ADDRESS" --rpc-url "$ETH_RPC"

# Cosmos receiver should still hold voucher representation.
grpcurl -plaintext \
  -d "{\"address\":\"$COSMOS_USER_ADDRESS\"}" \
  "$COSMOS_GRPC" cosmos.bank.v1beta1.Query/AllBalances | jq '.balances'

# Relayer submitter fee balances.
cast balance "$ETH_SUBMITTER_ADDRESS" --rpc-url "$ETH_RPC"

grpcurl -plaintext \
  -d "{\"address\":\"$COSMOS_SUBMITTER_ADDRESS\",\"denom\":\"stake\"}" \
  "$COSMOS_GRPC" cosmos.bank.v1beta1.Query/Balance | jq -r '.balance.amount'
```

### Full flow: Cosmos -> Ethereum -> Cosmos

Use this when the original packet send happened on Cosmos and you want to manually
execute both the receive on Ethereum and the acknowledgement back on Cosmos.

**Step 1: Trigger Cosmos -> Ethereum send packet.**

Real scenario:

- Actor/workflow: user wallet/application module (application-side sender) signs and broadcasts on Cosmos.
- Offchain interaction: wallet/backend signing stack and Cosmos node/RPC.
- ZKP/verification flow: none at this step; no relayer/prover interaction yet.
Transaction handling chain: Cosmos (this command submits the transaction on Cosmos).

```shell
just demo-eureka-manual-relay send-cosmos-transfer \
  --cosmos-grpc "$COSMOS_GRPC" \
  --chain-id "$COSMOS_CHAIN_ID" \
  --mnemonic \""$COSMOS_USER_MNEMONIC"\" \
  --from-name sender \
  --source-client-id "$COSMOS_CLIENT_ID" \
  --receiver "$ETH_USER_ADDRESS" \
  --denom stake \
  --amount 2000000000 \
  > /tmp/cosmos_send.json
cat /tmp/cosmos_send.json
COSMOS_SEND_TX=$(jq -r '.source_tx_id' /tmp/cosmos_send.json)
```

Step inputs (non-RPC):

- `COSMOS_USER_MNEMONIC`: mnemonic for the Cosmos user account from bootstrap logs.
- `COSMOS_CLIENT_ID`: Cosmos-side IBC client id from bootstrap env.
- `ETH_USER_ADDRESS`: Ethereum receiver address from bootstrap env.
- `--denom` and `--amount`: source Cosmos asset and amount (base units).
- `COSMOS_SEND_TX`: output of this step (`/tmp/cosmos_send.json`), used in step 2.

Balance check after this step:

Balance-check inputs (non-RPC):

- `SRC_DENOM`: must match the denom used in step 1 (`stake` in the example).

```shell
# If you used a denom other than stake above, update SRC_DENOM to match.
SRC_DENOM=stake
grpcurl -plaintext \
  -d "{\"address\":\"$COSMOS_USER_ADDRESS\",\"denom\":\"$SRC_DENOM\"}" \
  "$COSMOS_GRPC" cosmos.bank.v1beta1.Query/Balance | jq -r '.balance.amount'
```

**Step 2: Build receive relay tx for Ethereum from the Cosmos send tx hash.**

Real scenario:

- Actor/workflow: relayer service observes source tx, gathers source proofs, and builds destination relay tx bytes for Ethereum.
- Offchain interaction: relayer backend plus SP1 prover service when enabled.
- ZKP/verification flow: relayer constructs Cosmos-state proof payload and requests SP1 prover output when `COSMOS_LC_ON_ETH=sp1`.
- Fast-local demo: prover output is typically mocked.
Transaction handling chain: Ethereum (target chain for generated relay tx; submit in step 3).

```shell
# Use COSMOS_SEND_TX from step 1 above, or set a known tx hash directly.
COSMOS_SEND_TX=${COSMOS_SEND_TX:-<cosmos_txhash_string>}

just demo-eureka-manual-relay relay-by-tx \
  --relayer-grpc "$RELAYER_GRPC" \
  --src-chain "$COSMOS_CHAIN_ID" \
  --dst-chain "$ETH_CHAIN_ID" \
  --source-tx-id "$COSMOS_SEND_TX" \
  --src-client-id "$COSMOS_CLIENT_ID" \
  --dst-client-id "$ETH_CLIENT_ID" \
  > /tmp/cosmos_to_eth_recv.json
cat /tmp/cosmos_to_eth_recv.json
ETH_RELAY_TX_HEX=$(jq -r '.tx_hex' /tmp/cosmos_to_eth_recv.json)
ETH_TO=$(jq -r '.address' /tmp/cosmos_to_eth_recv.json)
```

Step inputs (non-RPC):

- `COSMOS_SEND_TX`: Cosmos send tx hash from step 1.
- `COSMOS_CHAIN_ID` and `ETH_CHAIN_ID`: source/destination chain ids from bootstrap env.
- `COSMOS_CLIENT_ID` and `ETH_CLIENT_ID`: source/destination IBC client ids from bootstrap env.
- `ETH_RELAY_TX_HEX`: output tx bytes for step 3 submit.
- `ETH_TO`: Ethereum contract target for the relayer calldata (the `to` field of the raw tx). In these ICS20 flows this is typically `ICS26_ADDRESS` (`ICS26Router`) on the destination Ethereum chain. It is returned by `relay-by-tx` as `.address`; pass it unchanged to `submit-eth --to`.

**Step 3: Submit receive relay tx on Ethereum.**

Real scenario:

- Actor/workflow: relayer submitter service signs and submits the transaction to Ethereum.
- Offchain interaction: relayer tx-manager and Ethereum RPC provider.
- ZKP/verification flow: Ethereum verifies Cosmos-origin proof through the SP1/Tendermint light-client path, with relayer/prover as proof creator and Ethereum on-chain light client as verifier.
- Fast-local demo: proof generation may be mocked.
Transaction handling chain: Ethereum (this command submits the transaction on Ethereum).

```shell
just demo-eureka-manual-relay submit-eth \
  --eth-rpc "$ETH_RPC" \
  --private-key "$ETH_SUBMITTER_PRIVATE_KEY" \
  --to "$ETH_TO" \
  --gas 15000000 \
  --tx-hex "$ETH_RELAY_TX_HEX" \
  > /tmp/cosmos_to_eth_recv_submit.json
cat /tmp/cosmos_to_eth_recv_submit.json
ETH_RECV_TXHASH=$(jq -r '.tx_hash' /tmp/cosmos_to_eth_recv_submit.json)
```

Step inputs (non-RPC):

- `ETH_SUBMITTER_PRIVATE_KEY`: key of Ethereum submitter account from bootstrap logs.
- `ETH_TO`: Ethereum contract target for the relayer calldata (the `to` field of the raw tx). In these ICS20 flows this is typically `ICS26_ADDRESS` (`ICS26Router`) on the destination Ethereum chain. It is returned by `relay-by-tx` as `.address`; pass it unchanged to `submit-eth --to`.
- `ETH_RELAY_TX_HEX`: relay tx bytes returned in step 2.
- `ETH_RECV_TXHASH`: output of this step (`/tmp/cosmos_to_eth_recv_submit.json`), used in step 4.

Failure behavior at this step:

- If this submit succeeds, destination delivery is immediate (Ethereum receiver can see representation tokens before source acknowledgement is relayed).
- If the receive path produces an error acknowledgement, continue with steps 4 and 5; source-chain refund is applied when that error acknowledgement is submitted back on source.
- If this tx fails before acknowledgement is written (for example, proof/gas failure), fix and re-run step 3, then continue.

Balance check after this step:

Balance-check inputs (non-RPC):

- `SRC_DENOM`: Cosmos source denom that was transferred from step 1.
- `IBC_DENOM_PATH`: derived as `transfer/${ETH_CLIENT_ID}/${SRC_DENOM}`.
- `IBC_ERC20_ADDRESS`: derived from `ICS20_ADDRESS + IBC_DENOM_PATH`; do not enter manually.

```shell
# Resolve representation token address and query balances on Ethereum.
SRC_DENOM=${SRC_DENOM:-stake}
IBC_DENOM_PATH="transfer/${ETH_CLIENT_ID}/${SRC_DENOM}"
IBC_ERC20_ADDRESS=$(cast call "$ICS20_ADDRESS" "ibcERC20Contract(string)(address)" "$IBC_DENOM_PATH" --rpc-url "$ETH_RPC")
echo "$IBC_ERC20_ADDRESS"

# Receiver representation balance.
cast call "$IBC_ERC20_ADDRESS" "balanceOf(address)(uint256)" "$ETH_USER_ADDRESS" --rpc-url "$ETH_RPC"

# ICS20-side representation balance (expected 0 in default test path).
cast call "$IBC_ERC20_ADDRESS" "balanceOf(address)(uint256)" "$ICS20_ADDRESS" --rpc-url "$ETH_RPC"
```

**Step 4: Build acknowledgement relay tx for Cosmos from the Ethereum receive tx hash.**

Real scenario:

- Actor/workflow: relayer service builds acknowledgement relay payload for Cosmos from Ethereum-side state/proof data.
- Offchain interaction: relayer backend and upstream Ethereum node/proof-data services.
- ZKP/verification flow: Ethereum-side acknowledgement proof data is prepared here for Cosmos verification in step 5.
- Fast-local demo: with `ETH_LC_ON_COSMOS=dummy`, this is not a real verification path.
Transaction handling chain: Cosmos (target chain for generated relay tx; submit in step 5).

```shell
just demo-eureka-manual-relay relay-by-tx \
  --relayer-grpc "$RELAYER_GRPC" \
  --src-chain "$ETH_CHAIN_ID" \
  --dst-chain "$COSMOS_CHAIN_ID" \
  --source-tx-id "$ETH_RECV_TXHASH" \
  --src-client-id "$ETH_CLIENT_ID" \
  --dst-client-id "$COSMOS_CLIENT_ID" \
  > /tmp/cosmos_to_eth_ack.json
cat /tmp/cosmos_to_eth_ack.json
COSMOS_ACK_TX_HEX=$(jq -r '.tx_hex' /tmp/cosmos_to_eth_ack.json)
```

Step inputs (non-RPC):

- `ETH_RECV_TXHASH`: Ethereum receive tx hash from step 3.
- `ETH_CHAIN_ID` and `COSMOS_CHAIN_ID`: source/destination chain ids from bootstrap env.
- `ETH_CLIENT_ID` and `COSMOS_CLIENT_ID`: source/destination IBC client ids from bootstrap env.
- `COSMOS_ACK_TX_HEX`: output tx bytes for step 5 submit.

**Step 5: Submit acknowledgement relay tx on Cosmos.**

Real scenario:

- Actor/workflow: relayer submitter service signs and broadcasts to Cosmos.
- Offchain interaction: relayer tx-submitter integrated with Cosmos node/RPC infrastructure.
- ZKP/verification flow: Cosmos enforces source-chain acknowledgement verification by checking Ethereum-origin acknowledgement proof using configured Ethereum light client mode (`full` or `attestor-native`).
- Fast-local demo: `dummy` mode skips real verification.
Transaction handling chain: Cosmos (this command submits the transaction on Cosmos).

```shell
just demo-eureka-manual-relay submit-cosmos \
  --cosmos-grpc "$COSMOS_GRPC" \
  --chain-id "$COSMOS_CHAIN_ID" \
  --mnemonic \""$COSMOS_SUBMITTER_MNEMONIC"\" \
  --from-name relayer \
  --fees 2000stake \
  --gas 2000000 \
  --tx-hex "$COSMOS_ACK_TX_HEX"
```

Step inputs (non-RPC):

- `COSMOS_SUBMITTER_MNEMONIC`: mnemonic for Cosmos relayer submitter from bootstrap logs.
- `COSMOS_ACK_TX_HEX`: acknowledgement relay tx bytes from step 4 output.
- `--fees` and `--gas`: local submit parameters; increase if Cosmos tx simulation fails.

Failure behavior at this step:

- Success acknowledgement: transfer is finalized and source-chain sender remains debited after step 1.
- Error acknowledgement: source-chain refund is executed in this step, restoring source-chain sender funds.
- Rollback semantics: there is no destination-side rollback after a successful receive; the only rollback path is a source-chain refund triggered by error acknowledgement or timeout.
- If the relayer stops/crashes before submitting acknowledgement, the bridge stays pending: destination delivery (if already received) remains visible, but source-chain finalization/refund does not progress until step 5 is submitted.
- If step 5 submit fails or is skipped, source-chain finalization/refund does not happen yet; re-run step 5.
- Timeout refund is only valid when destination never wrote a packet receipt. After a successful destination receive, timeout is not the fallback path.

Balance check after this step:

Balance-check inputs (non-RPC):

- `SRC_DENOM`: source Cosmos denom from step 1.
- `IBC_ERC20_ADDRESS`: derived from `ICS20_ADDRESS + IBC_DENOM_PATH` (or reused if already set).
- `ETH_SUBMITTER_ADDRESS`: exported directly by bootstrap env block alongside submitter private key.
- `COSMOS_SUBMITTER_ADDRESS`: exported directly by bootstrap env block alongside submitter mnemonic.

```shell
# Success ack: source sender remains debited from step 1.
# Error ack: source sender is refunded during acknowledgement handling.
SRC_DENOM=${SRC_DENOM:-stake}
grpcurl -plaintext \
  -d "{\"address\":\"$COSMOS_USER_ADDRESS\",\"denom\":\"$SRC_DENOM\"}" \
  "$COSMOS_GRPC" cosmos.bank.v1beta1.Query/Balance | jq -r '.balance.amount'

# Ethereum representation balances should remain consistent with post-step-3 value.
IBC_DENOM_PATH="transfer/${ETH_CLIENT_ID}/${SRC_DENOM}"
IBC_ERC20_ADDRESS=${IBC_ERC20_ADDRESS:-$(cast call "$ICS20_ADDRESS" "ibcERC20Contract(string)(address)" "$IBC_DENOM_PATH" --rpc-url "$ETH_RPC")}
cast call "$IBC_ERC20_ADDRESS" "balanceOf(address)(uint256)" "$ETH_USER_ADDRESS" --rpc-url "$ETH_RPC"
cast call "$IBC_ERC20_ADDRESS" "balanceOf(address)(uint256)" "$ICS20_ADDRESS" --rpc-url "$ETH_RPC"

# Relayer submitter fee balances.
cast balance "$ETH_SUBMITTER_ADDRESS" --rpc-url "$ETH_RPC"

grpcurl -plaintext \
  -d "{\"address\":\"$COSMOS_SUBMITTER_ADDRESS\",\"denom\":\"stake\"}" \
  "$COSMOS_GRPC" cosmos.bank.v1beta1.Query/Balance | jq -r '.balance.amount'
```
