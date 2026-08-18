import * as React from "react";
import { createRoot } from "react-dom/client";
import { Box, MantineProvider, createTheme } from "@mantine/core";
import "@mantine/core/styles.css";
import { createAuthClient } from "lib/uiblocks/auth/frontend/auth_client";
import {
  authTargetFromURL,
  createBrowserAuthAdapter,
} from "lib/uiblocks/auth/frontend/auth_model";
import { AuthGate } from "lib/uiblocks/auth/frontend/AuthGate.mantine";
import type { LoginPresentationOptions } from "lib/uiblocks/auth/frontend/LoginPanel.mantine";
import { createBrowserTransport } from "lib/uiblocks/frontend/browser_transport";

type Bootstrap = {
  basePath?: string;
  grpcBasePath?: string;
  presentation?: LoginPresentationOptions;
};

declare global {
  interface Window {
    __ENPROXY_AUTH__?: Bootstrap;
  }
}

const bootstrap = window.__ENPROXY_AUTH__ ?? {};
const target = authTargetFromURL(window.location.href);
const presentation: LoginPresentationOptions = {
  productName: "Application",
  ...bootstrap.presentation,
};
const client = createAuthClient(
  createBrowserTransport(bootstrap.grpcBasePath ?? "./grpc"),
);
const browser = createBrowserAuthAdapter();
const theme = createTheme({
  fontFamily: "Verdana, Geneva, sans-serif",
  headings: { fontFamily: "Georgia, Times, serif" },
  primaryColor: "teal",
});

function App() {
  return (
    <AuthGate
      browser={browser}
      client={client}
      target={target}
      presentation={presentation}
      onAuthorized={(_profile, resolvedTarget) => {
        browser.navigate(resolvedTarget);
      }}
    >
      <Box mih="100vh" />
    </AuthGate>
  );
}

createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <MantineProvider theme={theme}>
      <App />
    </MantineProvider>
  </React.StrictMode>,
);
