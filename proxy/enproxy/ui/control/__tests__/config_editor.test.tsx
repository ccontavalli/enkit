import * as React from "react";
import { MantineProvider } from "@mantine/core";
import { fireEvent, render, screen } from "@testing-library/react";
import {
  ConfigEditor,
  authenticationModuleReferences,
  decodeByteField,
  encodeByteField,
  policyReferences,
  renameAuthenticationModule,
  renamePolicy,
  routeAuthorizationIssue,
  type ConfigDraft,
} from "../config_editor";

class TestResizeObserver implements ResizeObserver {
  disconnect() {}
  observe() {}
  unobserve() {}
}

global.ResizeObserver = TestResizeObserver;

function openEditorSection(name: string) {
  fireEvent.click(screen.getByRole("button", { name }));
}

function configuredDraft(): ConfigDraft {
  return {
    authenticationmodules: {
      login: {
        policy: "staff",
        hosted: {
          publicurl: "https://app.example.test/login/",
          methods: ["email", "google", "github", "redirect"],
          email: {},
          google: {},
          github: {},
          redirect: {},
        },
      },
    },
    policies: { staff: { rules: ["+domain:example.com"] } },
    mapping: [
      { auth: "login", policy: "staff", target: { proxy: {} } },
      { auth: "public", module: "login", target: { authentication: {} } },
    ],
    muxes: {
      private: { mapping: [{ auth: "login", policy: "staff", target: { proxy: {} } }] },
    },
  };
}

describe("authentication and policy configuration", () => {
  it("renames modules and policies across all references", () => {
    const renamedModule = renameAuthenticationModule(configuredDraft(), "login", "primary");
    expect(renamedModule.authenticationmodules?.primary).toBeDefined();
    expect(renamedModule.authenticationmodules?.login).toBeUndefined();
    expect(renamedModule.mapping?.[0]?.auth).toBe("primary");
    expect(renamedModule.mapping?.[1]?.module).toBe("primary");
    expect(renamedModule.muxes?.private?.mapping?.[0]?.auth).toBe("primary");

    const renamedPolicy = renamePolicy(renamedModule, "staff", "employees");
    expect(renamedPolicy.policies?.employees).toBeDefined();
    expect(renamedPolicy.authenticationmodules?.primary?.policy).toBe("employees");
    expect(renamedPolicy.mapping?.[0]?.policy).toBe("employees");
    expect(renamedPolicy.muxes?.private?.mapping?.[0]?.policy).toBe("employees");
  });

  it("makes implicit default-module references explicit when renaming it", () => {
    const config: ConfigDraft = {
      authenticationmodules: { default: { hosted: { methods: ["email"] } } },
      mapping: [
        { target: { proxy: {} } },
        { auth: "required", target: { proxy: {} } },
        { auth: "public", target: { proxy: {} } },
        { auth: "public", target: { authentication: {} } },
      ],
      muxes: {
        private: { mapping: [{ auth: "default", target: { proxy: {} } }] },
      },
    };

    const renamed = renameAuthenticationModule(config, "default", "primary");
    expect(renamed.authenticationmodules?.default).toBeUndefined();
    expect(renamed.authenticationmodules?.primary).toBeDefined();
    expect(renamed.mapping?.[0]?.auth).toBe("primary");
    expect(renamed.mapping?.[1]?.auth).toBe("primary");
    expect(renamed.mapping?.[2]?.auth).toBe("public");
    expect(renamed.mapping?.[3]?.auth).toBe("public");
    expect(renamed.mapping?.[3]?.module).toBe("primary");
    expect(renamed.muxes?.private?.mapping?.[0]?.auth).toBe("primary");
  });

  it("reports references that protect modules and policies from deletion", () => {
    const config = configuredDraft();
    expect(authenticationModuleReferences(config, "login")).toEqual([
      "default route 1",
      "default route 2",
      "private route 1",
    ]);
    expect(policyReferences(config, "staff")).toEqual([
      "default route 1",
      "private route 1",
      "authentication module login",
    ]);
  });

  it("tracks and rewrites implicit references to the default route policy", () => {
    const config: ConfigDraft = {
      policies: {
        default: { rules: ["+dest-port:22"] },
        explicit: { rules: ["+group:operators"] },
      },
      mapping: [
        { target: { nassh: {} } },
        { auth: "required", target: { proxy: {} } },
        { auth: "public", target: { proxy: {} } },
        { policy: "explicit", target: { proxy: {} } },
        { target: { authentication: {} } },
      ],
      muxes: {
        private: { mapping: [{ target: { proxy: {} } }] },
      },
    };

    expect(policyReferences(config, "default")).toEqual([
      "default route 1",
      "default route 2",
      "private route 1",
    ]);

    const renamed = renamePolicy(config, "default", "baseline");
    expect(renamed.mapping?.[0]?.policy).toBe("baseline");
    expect(renamed.mapping?.[1]?.policy).toBe("baseline");
    expect(renamed.mapping?.[2]?.policy).toBeUndefined();
    expect(renamed.mapping?.[3]?.policy).toBe("explicit");
    expect(renamed.mapping?.[4]?.policy).toBeUndefined();
    expect(renamed.muxes?.private?.mapping?.[0]?.policy).toBe("baseline");
  });

  it("counts implicit references to the default authentication module", () => {
    const config: ConfigDraft = {
      authenticationmodules: { default: { hosted: { methods: ["email"] } } },
      mapping: [
        { target: { proxy: {} } },
        { auth: "required", target: { proxy: {} } },
        { auth: "public", target: { proxy: {} } },
        { auth: "public", target: { authentication: {} } },
      ],
      muxes: {
        private: { mapping: [{ auth: "default", target: { proxy: {} } }] },
      },
    };

    expect(authenticationModuleReferences(config, "default")).toEqual([
      "default route 1",
      "default route 2",
      "default route 4",
      "private route 1",
    ]);
  });

  it("edits byte-backed templates as UTF-8 text and stores base64", async () => {
    const config = configuredDraft();
    const hosted = config.authenticationmodules?.login?.hosted;
    const email = hosted?.["email"] as Record<string, unknown>;
    email["SubjectTemplate"] = encodeByteField("Welcome, café");
    const onChange = jest.fn();

    render(<MantineProvider><ConfigEditor config={config} error="" onChange={onChange} /></MantineProvider>);
    openEditorSection("Authentication modules");
    fireEvent.click(screen.getAllByRole("button", { name: "Edit" })[0]!);
    fireEvent.click(await screen.findByRole("button", { name: "Advanced email settings" }));
    const subjectTemplate = await screen.findByLabelText("Subject template");
    expect(subjectTemplate).toHaveValue("Welcome, café");
    fireEvent.change(subjectTemplate, { target: { value: "Hello {{.URL}}" } });
    fireEvent.click(screen.getByRole("button", { name: "Save module" }));

    const saved = onChange.mock.calls[0]?.[0] as ConfigDraft;
    const savedEmail = saved.authenticationmodules?.login?.hosted?.["email"] as Record<string, unknown>;
    expect(savedEmail["SubjectTemplate"]).toBe(encodeByteField("Hello {{.URL}}"));
    expect(decodeByteField(savedEmail["SubjectTemplate"])).toBe("Hello {{.URL}}");
  });

  it("creates hosted modules with the displayed relative-target default", async () => {
    const onChange = jest.fn();
    render(<MantineProvider><ConfigEditor config={{}} error="" onChange={onChange} /></MantineProvider>);
    openEditorSection("Authentication modules");
    fireEvent.click(screen.getByRole("button", { name: "Add authentication module" }));
    fireEvent.change(await screen.findByLabelText(/Module name/), { target: { value: "login" } });
    fireEvent.change(screen.getByLabelText(/Public URL/), { target: { value: "https://app.example.test/login/" } });

    fireEvent.click(screen.getByLabelText("Email link"));
    const advancedHosted = screen.getByRole("button", { name: "Advanced hosted routing and cookie settings" });
    fireEvent.click(advancedHosted);
    expect(await screen.findByRole("switch", { name: /Allow relative targets/ })).toBeChecked();
    fireEvent.click(screen.getByRole("button", { name: "Save module" }));

    const saved = onChange.mock.calls[0]?.[0] as ConfigDraft;
    expect(saved.authenticationmodules?.login?.hosted?.["allowrelativetargets"]).toBe(true);
  });

  it("exposes every hosted method through structured graphical controls", async () => {
    render(<MantineProvider><ConfigEditor config={configuredDraft()} error="" onChange={() => undefined} /></MantineProvider>);
    openEditorSection("Authentication modules");
    fireEvent.click(screen.getAllByRole("button", { name: "Edit" })[0]!);
    expect(await screen.findByLabelText(/Public URL/)).toBeInTheDocument();
    expect(screen.getByLabelText("SMTP host")).toBeInTheDocument();
    expect(screen.queryByLabelText("OAuth client ID")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Authentication service URL")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Google" }));
    expect(await screen.findByLabelText("OAuth client ID")).toBeInTheDocument();
    expect(screen.queryByLabelText("SMTP host")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "GitHub" }));
    expect(await screen.findByLabelText("OAuth client ID")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "External SSO" }));
    expect(await screen.findByLabelText(/Authentication service URL/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Advanced hosted routing and cookie settings" }));
    expect(await screen.findByRole("switch", { name: /Allow relative targets/ })).toBeChecked();
    expect(screen.getByRole("switch", { name: /Secure cookies/ })).toBeChecked();
    expect(screen.getAllByLabelText("Who may authenticate")[0]).toHaveValue("Named policy");
  });

  it("explains which routes can supply destination policy facts", () => {
    const config: ConfigDraft = {
      proxymodules: {
        ip: { to: "https://192.0.2.10" },
      },
      policies: {
        network: { rules: ["&dest-ip:192.0.2.0/24", "+user:alice"] },
        domain: { rules: ["&dest-domain:example.test", "+user:alice"] },
      },
    };

    expect(routeAuthorizationIssue(config, {
      policy: "network",
      target: { proxy: { to: "https://backend.example.test" } },
    })).toContain("Use dest-domain");
    expect(routeAuthorizationIssue(config, {
      policy: "network",
      module: "ip",
      target: { proxy: {} },
    })).toBe("");
    expect(routeAuthorizationIssue(config, {
      policy: "domain",
      target: { control: {} },
    })).toContain("do not provide the destination");
    expect(routeAuthorizationIssue(config, {
      policy: "network",
      target: { nassh: {} },
    })).toBe("");
  });

  it("navigates configuration sections without rendering one giant form", () => {
    render(<MantineProvider><ConfigEditor config={configuredDraft()} error="" onChange={() => undefined} /></MantineProvider>);
    expect(screen.getByRole("heading", { name: "Configuration overview" })).toBeInTheDocument();

    openEditorSection("Policies");
    expect(screen.getByRole("heading", { name: "Policies" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Authentication modules" })).not.toBeInTheDocument();

    expect(screen.queryByRole("button", { name: "private routes" })).not.toBeInTheDocument();
    openEditorSection("Routes");
    expect(screen.getByRole("heading", { name: "Routes" })).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Mux" })).toHaveValue("default");
  });

  it("makes required names and duplicate names visible for inline creation", () => {
    const onChange = jest.fn();
    render(<MantineProvider><ConfigEditor config={configuredDraft()} error="" onChange={onChange} /></MantineProvider>);

    openEditorSection("Handler instances");
    const instanceName = screen.getByRole("textbox", { name: /New instance name/ });
    const addInstance = screen.getByRole("button", { name: "Add instance" });
    expect(instanceName).toBeRequired();
    expect(addInstance).toBeDisabled();
    fireEvent.change(instanceName, { target: { value: "backend" } });
    expect(addInstance).toBeEnabled();
    fireEvent.click(addInstance);
    expect((onChange.mock.calls[0]?.[0] as ConfigDraft).proxymodules?.backend).toBeDefined();

    openEditorSection("Muxes");
    const muxName = screen.getByRole("textbox", { name: /New mux/ });
    const addMux = screen.getByRole("button", { name: "Add mux" });
    expect(muxName).toBeRequired();
    expect(addMux).toBeDisabled();
    fireEvent.change(muxName, { target: { value: "private" } });
    expect(screen.getByText("A mux with this name already exists.")).toBeInTheDocument();
    expect(addMux).toBeDisabled();
    fireEvent.change(muxName, { target: { value: "public" } });
    expect(addMux).toBeEnabled();
  });

  it("keeps effective graphical previews read only", () => {
    const onChange = jest.fn();
    render(<MantineProvider><ConfigEditor config={configuredDraft()} error="" onChange={onChange} readOnly /></MantineProvider>);
    openEditorSection("Authentication modules");

    const edit = screen.getAllByRole("button", { name: "Edit" })[0]!;
    expect(edit).toBeDisabled();
    fireEvent.click(edit);
    expect(screen.queryByLabelText(/Module name/)).not.toBeInTheDocument();
    expect(onChange).not.toHaveBeenCalled();
  });
});
