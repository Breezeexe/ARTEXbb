// Handle only workspace authentication. Page-specific data stays in each test.
export function workspaceFixture(route, pathname) {
  const request = route.request();
  if (pathname === "/api/auth/workspace" && request.method() === "POST") {
    return route.fulfill({ json: { token: "workspace-fixture" } });
  }
  if (pathname === "/api/me" && request.method() === "GET") {
    return route.fulfill({ json: { id: 1, username: "fixture", auth_method: "local_workspace" } });
  }
  return null;
}
