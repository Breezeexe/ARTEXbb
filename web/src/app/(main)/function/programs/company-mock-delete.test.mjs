import { mockHandle as request } from "@/lib/mock/handler";

import assert from "node:assert/strict";
import test from "node:test";

test("mock program deletion requires exact confirmation and keeps shared assets", async () => {
  const programs = () => request("GET", "/companies");
  const assets = async () => structuredClone(await request("GET", "/assets?limit=1000"));
  const [target] = await programs();
  const other = await request("POST", "/companies", JSON.stringify({ name: "Independent program", scope: [] }));
  const before = await programs();
  const assetSnapshot = await assets();
  const path = `/companies/${target.id}`;
  assert.ok(
    assetSnapshot.assets.some((asset) => asset.company_id === target.id),
    "test must cover attributed assets",
  );

  for (const [url, body] of [
    [path, '{"delete_assets":true}'],
    [path, undefined],
    [path, "null"],
    [path, `{"confirm_program_id":${other.id}}`],
    [path, `{"confirm_program_id":"${target.id}"}`],
    [path, `{"confirm_program_id":${target.id},"delete_assets":true}`],
    [`${path}?confirm_program_id=${target.id}`, `{"confirm_program_id":${target.id}}`],
  ]) {
    await assert.rejects(request("DELETE", url, body), { status: 400 });
    assert.deepEqual(await programs(), before);
    assert.deepEqual(await assets(), assetSnapshot);
  }

  assert.deepEqual(await request("DELETE", path, `{ "confirm_program_id": ${target.id} }`), {
    deleted: 1,
    assets_deleted: 0,
  });
  assert.deepEqual(
    await programs(),
    before.filter((program) => program.id !== target.id),
  );
  const detached = structuredClone(assetSnapshot);
  for (const asset of detached.assets) {
    if (asset.company_id === target.id) delete asset.company_id;
  }
  assert.deepEqual(await assets(), detached);
  await assert.rejects(request("DELETE", path, `{"confirm_program_id":${target.id}}`), { status: 404 });
});
