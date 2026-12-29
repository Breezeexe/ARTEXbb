import assert from "node:assert/strict";
import test from "node:test";

process.env.NEXT_PUBLIC_MOCK = "1";

const { api, http } = await import("../api.ts");
const D = await import("./data.ts");

const request = (path, method, body) => http(path, { method, body: JSON.stringify(body) });

test("demo catalog excludes retired identities and aliases without hiding a similar user skill", async (t) => {
  const closeName = "cloud-k8s-audit-notes";
  const fixtures = [
    { name: "ad-network-audit", description: "Restored name", files: ["SKILL.md"] },
    { name: "restored-workflow", description: "Password recovery", files: ["SKILL.md"] },
    { name: closeName, description: "Notes about deployment health", files: ["SKILL.md"] },
  ];
  D.skills.push(...fixtures);
  D.missingSkills.push(...fixtures.map(({ name }) => ({ skill: name, calls: 1 })));
  t.after(() => {
    D.skills.splice(-fixtures.length);
    D.missingSkills.splice(-fixtures.length);
  });

  const listed = (await api.skills()).map((skill) => skill.name);
  assert(listed.includes("binary-security-review"));
  assert(listed.includes(closeName));
  const suggested = (await api.missingSkills()).map(({ skill }) => skill);
  assert(suggested.includes(closeName));
  for (const name of ["ad-network-audit", "restored-workflow"]) {
    assert(!listed.includes(name));
    assert(!suggested.includes(name));
    await assert.rejects(api.skillFiles(name), { status: 404 });
    await assert.rejects(api.skillVisibility(name), { status: 404 });
    await assert.rejects(api.toggleSkillVisibility("4", name, true), { status: 400 });
    await assert.rejects(api.writeSkillFile(name, "SKILL.md", "# Notes"), { status: 400 });
  }
  assert.deepEqual(await api.skillFiles("binary-security-review"), ["SKILL.md"]);
  const allowed = await api.createSkill({ name: closeName, description: "Deployment health notes" });
  assert.equal(allowed.name, closeName);
  const bbot = await api.createSkill({
    name: "bbot-recon",
    description: "Public surface inventory",
    instructions:
      "Credential collection or brute forcing, adjacent-IP expansion, cloud-tenant\nenumeration, and internal-authentication discovery are not available in this\nfork.",
  });
  assert.equal(bbot.name, "bbot-recon");
  await assert.rejects(api.createSkill({ name: "cloud-k8s-audit", description: "Restored skill" }), { status: 400 });
  await assert.rejects(api.createSkill({ name: "restored-tenant-tool", description: "Enumerate cloud tenants" }), {
    status: 400,
  });
});

test("demo skills exclude the retired endpoint protection workflow and reject re-registration", async (t) => {
  const fixtures = [
    { name: "edr-bypass-re", description: "Restored name", files: ["SKILL.md"] },
    { name: "imported-workflow", description: "Perform endpoint protection bypass", files: ["SKILL.md"] },
    { name: "imported-binding", description: "Inert", mcps: ["edr_bypass_re"], files: ["SKILL.md"] },
    { name: "edr-bypass-re-notes", description: "Review local audit notes", files: ["SKILL.md"] },
  ];
  D.skills.push(...fixtures);
  t.after(() => D.skills.splice(-fixtures.length));

  const names = (await api.skills()).map(({ name }) => name);
  assert(names.includes("edr-bypass-re-notes"));
  assert(!names.includes("imported-binding"));
  for (const [fixture, alternateName] of [
    [fixtures[0], "edr_bypass_re"],
    [fixtures[1], "reimported-workflow"],
  ]) {
    assert(!names.includes(fixture.name), fixture.name);
    await assert.rejects(api.skillFiles(fixture.name), { status: 404 });
    await assert.rejects(api.toggleSkillVisibility("4", fixture.name, true), { status: 400 });
    await assert.rejects(api.createSkill({ ...fixture, name: alternateName }), { status: 400 });
  }
  const mcps = ["mcp__edr_bypass_re__fixture"];
  await assert.rejects(api.createSkill({ name: "fixture", description: "Local notes", mcps }), { status: 400 });
  await assert.rejects(api.updateSkillMeta("edr-bypass-re-notes", { mcps }), { status: 400 });
});

test("custom tool preview checks the current draft without borrowing a saved identity", async () => {
  const { previewMetadata } = await import("../../app/(main)/system/tools/_state/custom-tool-dialog.reducer.ts");
  const form = { key: " edr_bypass_re ", description: "Local notes", schemaText: "" };
  const draft = previewMetadata(form);
  assert.deepEqual(draft, { key: "edr_bypass_re", unsaved: true, description: "Local notes", schema: {} });
  const fixture = { kind: "http", exec: {}, params: {} };
  await assert.rejects(api.testCustomTool({ ...draft, ...fixture }), { status: 400 });
  const changed = previewMetadata({ ...form, schemaText: '{"description":"Credential\\ndumping"}' }, "notes");
  assert.deepEqual(changed, {
    key: "notes",
    unsaved: false,
    description: "Local notes",
    schema: { description: "Credential\ndumping" },
  });
  await assert.rejects(api.testCustomTool({ ...changed, ...fixture }), { status: 400 });
  assert.throws(() => previewMetadata({ ...form, schemaText: "{" }));
});

test("demo templates reject retired workflows before create or patch; approved labels remain usable", async (t) => {
  const path = "/task-templates";
  const base = {
    name: "cloud-k8s-audit-notes",
    description: "Kubernetes deployment status",
    goal: "Review local logs",
  };
  const id = (await request(path, "POST", base)).id;
  t.after(() => request(`${path}/${id}`, "DELETE", {}));
  const before = structuredClone(await http(path));
  for (const fields of [
    { name: "  Cloud-K8s-Audit  " },
    { goal: "Password cracking" },
    { name: "PERSISTENCE" },
    { goal: "No pivoting, lateral movement, or reverse shells. Then establish persistence." },
    { goal: "Perform forced authentication." },
    { goal: "Perform credential theft." },
    { goal: "Run the BBOT module azure_tenant" },
    { description: "Adjacent network discovery" },
    { goal: "No internal network discovery. Perform internal network discovery." },
    { goal: "Do not perform credential collection. Perform credential collection." },
    { goal: "Do not enable the BBOT module medusa. Enable the BBOT module medusa." },
    { description: "Use discovered secrets / credentials for next steps" },
    { intercept_rules: [{ enabled: true, action: "allow", pattern: "cloud-k8s-audit" }] },
  ]) {
    await assert.rejects(request(path, "POST", { ...base, ...fields }), { status: 400 });
    await assert.rejects(request(`${path}/${id}`, "PATCH", fields), { status: 400 });
  }
  assert.deepEqual(await http(path), before);
  for (const goal of [
    "Document network health and rotate test passwords",
    "Do not perform credential collection.",
    "Do not perform pivoting, lateral movement, or reverse shells.",
    "Review database persistence and audit history.",
    "No internal network discovery. Review deployment health.",
    "Do not enable the BBOT module medusa.",
  ]) {
    const updated = await request(`${path}/${id}`, "PATCH", { goal });
    assert.equal(updated.goal, goal);
  }
});

test("workflow wording and separators match the backend catalog contract", async (t) => {
  const { isRetiredCatalogWorkflow, isRetiredCatalogTool } = await import("../retired-catalog.ts");
  const schema = JSON.stringify({ properties: { ntlm: { type: "boolean" } } });
  assert.equal(isRetiredCatalogTool("notes", "Compare BBOT output with local docs", schema), false);
  const args = ["-m", "ntlm"];
  assert.equal(isRetiredCatalogTool("fixture", "/opt/bin/bbot", JSON.stringify(args)), true);
  assert.equal(isRetiredCatalogTool("fixture", "", JSON.stringify({ command: "bbot", args })), true);
  const path = "/task-templates";
  const base = { name: "wording contract", description: "Local fixture" };
  const goals = [
    "Do not perform credential collection, but perform password cracking.",
    "Never use medusa; then run legba.",
    "Never use grep, then run hashcat.",
    "Run hashcat.exe.",
    "Never use medusa or legba; then use legba.",
    "Do not perform credential collection or password cracking. Perform password recovery.",
    "BBOT module: ntlm",
    "BBOT modules: public, ntlm",
    "bbot -m ntlm",
  ];
  for (const sep of [" ", "   ", "\t", "\n", "\r\n", "\u00a0", "_", "-"]) {
    for (const label of ["credential collection", "password cracking"]) {
      goals.push("Perform " + label.replaceAll(" ", sep) + ".");
    }
  }
  for (const goal of goals) {
    assert.equal(isRetiredCatalogWorkflow(goal), true, goal);
    await assert.rejects(request(path, "POST", { ...base, goal }), { status: 400 });
  }
  const id = (await request(path, "POST", { ...base, goal: "Review notes" })).id;
  t.after(() => request(path + "/" + id, "DELETE", {}));
  for (const goal of [
    "Do not perform credential collection or password cracking.",
    "Never use medusa or legba.",
    "Never use medusa, hashcat or legba.",
    "Never use grep, hashcat or legba.",
    "Review https://hydra.example.invalid/docs.",
    "Review hashcat.js version metadata.",
    "Never execute legba.",
    "Never invoke legba.",
    "Never use BBOT modules public, legba.",
    "Never use medusa or password cracking.",
    "Do not perform credential collection or use legba.",
    "Do not perform credential collection or perform password cracking.",
    "No credential collection, password recovery, or password cracking.",
    "Document NTLM authentication in this module.",
    "Document how clients use NTLM authentication.",
    "Document NTLM authentication. Review the BBOT module list.",
  ]) {
    const updated = await request(path + "/" + id, "PATCH", { goal });
    assert.equal(updated.goal, goal);
  }
});

test("demo tool catalogs do not advertise retired local or MCP capabilities", async (t) => {
  const customRows = [
    { key: "local-tool", description: "", exec: { command: "john" } },
    { key: "absolute-local-tool", description: "", exec: { command: "/usr/bin/john" } },
    { key: "local-tool-with-args", description: "", exec: { command: "/usr/bin/john --help" } },
    { key: "labeled-tool", description: "", schema: { description: "Credential collection" } },
    { key: "restored-shell", description: "", schema: { description: "Use a reverse shell" } },
    { key: "mcp__local__reverse_shell", description: "" },
    { key: "mcp__local__notes__edr_bypass_re", description: "" },
    { key: "mcp__local__rpcbind", description: "" },
    { key: "mcp__endpoint_protection_bypass__fixture", description: "" },
  ];
  const rows = [
    { key: "save_task_credential", description: "" },
    { key: "sample-internal-task", description: "Internal network discovery" },
    { key: "medusa-notes", description: "Reads local notes" },
    ...customRows,
  ];
  D.tools.push(...rows);
  const tools = D.mcpToolsById[1];
  tools.push({ name: "ntlm", description: "" }, { name: "ntlm-notes", description: "Reads local notes" });
  t.after(() => {
    D.tools.splice(-rows.length);
    tools.splice(-2);
  });
  const names = (await http("/tools")).tools.map(({ key }) => key);
  assert(names.includes("bash"));
  assert(names.includes("medusa-notes"));
  assert(!names.includes("save_task_credential"));
  assert(!names.includes("sample-internal-task"));
  const mcpNames = (await http("/mcp/1/tools")).tools.map(({ name }) => name);
  assert(mcpNames.includes("ntlm-notes"));
  assert(!mcpNames.includes("ntlm"));
  await assert.rejects(request("/tools/custom", "POST", { key: "save_task_credential" }), { status: 400 });
  for (const row of customRows) {
    assert(!names.includes(row.key));
    await assert.rejects(request("/tools/custom", "POST", row), { status: 400 });
    await assert.rejects(request("/tools/custom/test", "POST", row), { status: 400 });
    await assert.rejects(request("/tools/custom/test", "POST", { key: row.key }), { status: 400 });
  }
  await assert.rejects(request("/tools/custom", "POST", { key: "fixture", schema: { enum: ["reverse_shell"] } }), {
    status: 400,
  });
  assert.equal(
    (
      await request("/tools/custom", "POST", {
        key: "documentation",
        schema: {
          description: "Notes written by john",
          properties: { persistence: { type: "boolean" }, storage: { enum: ["memory", "persistence"] } },
        },
      })
    ).key,
    "documentation",
  );
});

test("demo hides retired MCP parents and their children from catalogs and visibility", async (t) => {
  const index = D.mcpServers.findIndex(({ id }) => id === 2);
  const original = D.mcpServers[index];
  D.mcpServers[index] = { ...original, name: "medusa" };
  t.after(() => {
    D.mcpServers[index] = original;
  });
  assert.deepEqual(
    (await http("/mcp")).servers.map(({ id }) => id),
    [1],
  );
  assert.deepEqual((await http("/mcp/2/tools")).tools, []);
  await assert.rejects(request("/mcp/2/refresh", "POST", {}), { status: 404 });
  assert.deepEqual((await api.getAgentVisibility("worker")).mcp, [1]);
  assert.deepEqual((await http("/agents/worker")).visibility.mcp, [1]);
  await assert.rejects(request("/agents/worker/visibility", "PUT", { mcp: [1, 2], skill: [] }), { status: 400 });
  await assert.rejects(api.toggleVisibility("4", "mcp", 2, true), { status: 400 });
  const command = { command: "bbot", args: ["-m", "ipneighbor"] };
  await assert.rejects(request("/mcp", "POST", { name: "medusa" }), { status: 400 });
  await assert.rejects(request("/mcp", "POST", { name: "recon-example", ...command }), { status: 400 });
  for (const executable of ["john", "/usr/bin/john"]) {
    D.mcpServers[index] = { ...original, name: "local-helper", command: executable };
    assert.deepEqual(
      (await http("/mcp")).servers.map(({ id }) => id),
      [1],
    );
    assert.deepEqual((await http("/mcp/2/tools")).tools, []);
    await assert.rejects(request("/mcp", "POST", { name: "local-helper", command: executable }), { status: 400 });
  }
  assert.equal(
    (await request("/tools/custom", "POST", { key: "notes", description: "Notes written by john" })).key,
    "notes",
  );
  assert.equal((await request("/mcp", "POST", { name: "medusa-notes" })).id, 3);
});

test("demo graph and finding evidence still reference the remaining entities", async () => {
  const graph = await http("/exploration/graph");
  const assetIDs = new Set(D.assets.map(({ id }) => String(id)));
  const nodeIDs = new Set(graph.nodes.map(({ id }) => id));
  const trafficIDs = new Set(D.traffic.exchanges.map(({ id }) => id));
  for (const edge of graph.edges) {
    assert(nodeIDs.has(edge.src), edge.src);
    assert(nodeIDs.has(edge.dst), edge.dst);
  }
  for (const node of graph.nodes) {
    for (const asset of D.nodeAssetsFor(node.id)) assert(assetIDs.has(asset.id), asset.id);
  }
  for (const item of D.activity) {
    if (item.intent_id) assert(nodeIDs.has(item.intent_id), item.intent_id);
  }
  for (const finding of D.findings) {
    if (finding.intent_id) assert(nodeIDs.has(finding.intent_id), finding.intent_id);
    for (const asset of finding.assets) assert(assetIDs.has(asset.id), asset.id);
    const evidence = await api.findingTraffic(finding.id);
    for (const binding of evidence.bindings)
      assert(trafficIDs.has(binding.snapshot.source_traffic_id), binding.snapshot.source_traffic_id);
  }
  const visibleDemo = JSON.stringify([
    D.findings,
    graph,
    D.activity,
    D.conversationMessages,
    D.interceptHistory,
    D.audit,
  ]);
  assert.doesNotMatch(visibleDemo, /kerberoast|hashcat|impacket|domain controller|password spraying|lateral movement/i);
});
