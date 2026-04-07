import { ClobClient, Side, OrderType } from "@polymarket/clob-client";
import { Wallet } from "ethers";

function toSide(side) {
  return String(side).toUpperCase() === "BUY" ? Side.BUY : Side.SELL;
}

async function main() {
  const raw = process.argv[2];
  if (!raw) {
    throw new Error("missing order payload");
  }

  const p = JSON.parse(raw);
  const signer = new Wallet(p.private_key);
  const creds = {
    apiKey: p.api_key,
    secret: p.api_secret,
    passphrase: p.api_passphrase,
  };

  const client = new ClobClient(
    p.host,
    p.chain_id,
    signer,
    creds,
    p.signature_type,
    p.funder,
  );

  const tickSize = await client.getTickSize(p.token_id);
  const negRisk = await client.getNegRisk(p.token_id);
  const side = toSide(p.side);
  const amount = side === Side.BUY ? p.size_usd : p.size_usd / Math.max(p.price, 1e-6);

  async function submitWith(credsToUse) {
    const c = new ClobClient(
      p.host,
      p.chain_id,
      signer,
      credsToUse,
      p.signature_type,
      p.funder,
    );
    return c.createAndPostMarketOrder(
      {
        tokenID: p.token_id,
        side,
        amount,
        price: p.price,
      },
      {
        tickSize,
        negRisk,
      },
      OrderType.FOK,
    );
  }

  let resp = await submitWith(creds);
  const isUnauthorized = String(resp?.error || "").toLowerCase().includes("unauthorized") || Number(resp?.status) === 401;
  if (isUnauthorized) {
    // Try deriving fresh API credentials from private key/session.
    const bootstrap = new ClobClient(p.host, p.chain_id, signer, undefined, p.signature_type, p.funder);
    const derived = await bootstrap.createOrDeriveApiKey();
    resp = await submitWith(derived);
  }

  if (resp?.error || resp?.success === false) {
    throw new Error(`order rejected: ${JSON.stringify(resp)}`);
  }

  process.stdout.write(JSON.stringify(resp));
}

main().catch((err) => {
  process.stderr.write(String(err?.stack || err));
  process.exit(1);
});
