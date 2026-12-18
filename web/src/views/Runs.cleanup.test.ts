import { createPinia, setActivePinia } from "pinia";
import { useSessionStore } from "../stores/session";
import { setLocale } from "../i18n";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { flushPromises, mount } from "@vue/test-utils";
import { createMemoryHistory, createRouter, RouterView } from "vue-router";
import Runs from "./Runs.vue";

const api = vi.hoisted(() => ({
  list: vi.fn(),
  projects: vi.fn(),
  trigger: vi.fn(),
  cleanup: vi.fn(),
  force: vi.fn(),
}));
vi.mock("../api/runs", () => ({
  listRuns: api.list,
  cleanupRuns: api.cleanup,
  forceCleanupRuns: api.force,
  triggerManual: api.trigger,
}));
vi.mock("../api/projects", () => ({ listProjects: api.projects }));
vi.mock("../api/parameters", async (original) => ({
  ...(await original<typeof import("../api/parameters")>()),
  getParameters: vi.fn().mockResolvedValue([]),
}));

type RowStatus =
  | "success"
  | "failed"
  | "partial_failed"
  | "rolled_back"
  | "running"
  | "queued";

const row = (id: string, status: RowStatus) => ({
  id,
  projectId: "p1",
  projectName: "Project",
  status,
  trigger: { type: "manual", branch: "main", commit: "abc1234", actor: "admin" },
  createdAt: "2026-10-30T00:00:00Z",
  durationMs: 1000,
});

let wrapper: ReturnType<typeof mount> | undefined;

async function open(path: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: "/runs", name: "runs", component: Runs },
      {
        path: "/runs/:id",
        name: "run-detail",
        component: { template: "<div>detail</div>" },
      },
    ],
  });
  await router.push(path);
  await router.isReady();
  wrapper = mount(RouterView, {
    attachTo: document.body,
    global: { plugins: [router], stubs: { Teleport: true } },
  });
  await flushPromises();
  return { view: wrapper, router };
}

beforeEach(() => {
  vi.clearAllMocks();
  setLocale("en");
  setActivePinia(createPinia());
  useSessionStore().setUser({ username: "admin", multiTenant: false });
  api.projects.mockResolvedValue([{ id: "p1", name: "Project" }]);
  api.list.mockResolvedValue({
    items: [row("r1", "success"), row("r2", "failed"), row("r3", "running")],
    total: 3,
    page: 1,
  });
  api.cleanup.mockResolvedValue({ deleted: 2, skipped: 0 });
  api.force.mockResolvedValue({ deleted: 1, skipped: 0 });
  vi.spyOn(window, "scrollTo").mockImplementation(() => {});
});

afterEach(() => {
  wrapper?.unmount();
  wrapper = undefined;
  vi.restoreAllMocks();
  setLocale("zh-CN");
});

describe("run history manual cleanup", () => {
  it("selects finished runs and cleans only the selected ids", async () => {
    const { view } = await open("/runs");
    const boxes = view.findAll<HTMLInputElement>(".run-select");
    expect(boxes).toHaveLength(3);
    expect(boxes[2]!.element.disabled).toBe(true);
    expect(view.find(".run-cleanup-btn").attributes("disabled")).toBeDefined();

    await view.get(".row-select-all input").setValue(true);
    await flushPromises();
    expect(view.get(".run-bulk-count").text()).toContain("2");
    const cleanSelected = view.findAll(".run-cleanup-btn")[0]!;
    expect(cleanSelected.attributes("disabled")).toBeUndefined();
    await cleanSelected.trigger("click");
    await flushPromises();
    expect(view.find(".cleanup-confirm-body").exists()).toBe(true);
    expect(view.get(".cleanup-confirm-hint").text()).toContain(
      "Only finished runs",
    );
    await view.get(".run-cleanup-confirm").trigger("click");
    await flushPromises();

    expect(api.cleanup).toHaveBeenCalledOnce();
    expect(api.cleanup.mock.calls[0]![0]).toEqual({
      runIds: ["r1", "r2"],
    });
    expect(view.find(".cleanup-confirm-body").exists()).toBe(false);
    expect(view.get(".run-cleanup-message").text()).toContain("Deleted 2");
    expect(api.list).toHaveBeenCalledTimes(2);
  });

  it("cleans runs matching the applied page filters", async () => {
    const { view } = await open(
      "/runs?projectId=p1&status=failed&q=release&after=2026-10-01T00:00:00Z",
    );
    expect(api.list.mock.calls[0]![0]).toMatchObject({
      projectId: "p1",
      status: "failed",
      q: "release",
    });
    const cleanFiltered = view.findAll(".run-cleanup-btn")[1]!;
    expect(cleanFiltered.attributes("disabled")).toBeUndefined();
    await cleanFiltered.trigger("click");
    await flushPromises();
    expect(view.get(".modal-sub").text()).toContain("current filters");
    await view.get(".run-cleanup-confirm").trigger("click");
    await flushPromises();
    expect(api.cleanup).toHaveBeenCalledWith(
      {
        projectId: "p1",
        status: "failed",
        q: "release",
        after: "2026-10-01T00:00:00.000Z",
      },
      expect.objectContaining({ throwOnUnauthorized: true }),
    );
  });

  it("disables filter cleanup while the active status is not finished", async () => {
    api.list.mockResolvedValue({
      items: [row("r3", "running")],
      total: 1,
      page: 1,
    });
    const { view } = await open("/runs?status=running");
    expect(api.list.mock.calls[0]![0].status).toBe("running");
    const cleanFiltered = view.findAll(".run-cleanup-btn")[1]!;
    expect(cleanFiltered.attributes("disabled")).toBeDefined();

    await view.get(".run-select").setValue(true);
    await flushPromises();
    // The running row is not selectable; nothing becomes available to clean.
    expect(view.get(".run-bulk-count").text()).toContain("0");
    expect(view.findAll(".run-cleanup-btn")[0]!.attributes("disabled")).toBeDefined();
    expect(
      view.get(".run-force-cleanup-btn").attributes("disabled"),
    ).toBeDefined();
  });

  it("offers a separate force-cleanup entry for selected unverified runs", async () => {
    const { view } = await open("/runs");
    await view.findAll(".run-select")[1]!.setValue(true);
    await flushPromises();
    expect(
      view.get(".run-force-cleanup-btn").attributes("disabled"),
    ).toBeUndefined();
    await view.get(".run-force-cleanup-btn").trigger("click");
    await flushPromises();
    expect(view.get(".modal-title").text()).toContain(
      "forced cleanup of unverified runs",
    );
    expect(view.get(".cleanup-confirm-hint").text()).toContain(
      "unresolved deployment/retry ledger",
    );
    await view.get(".run-cleanup-confirm").trigger("click");
    await flushPromises();
    expect(api.force).toHaveBeenCalledOnce();
    expect(api.force.mock.calls[0]![0]).toEqual({ runIds: ["r2"] });
    expect(api.cleanup).not.toHaveBeenCalled();
    expect(view.get(".run-cleanup-message").text()).toContain(
      "Force-cleaned 1",
    );
  });

  it("forces cleanup by current filters when nothing is selected", async () => {
    const { view } = await open(
      "/runs?projectId=p1&status=failed&q=release&after=2026-10-01T00:00:00Z",
    );
    await view.get(".run-force-cleanup-btn").trigger("click");
    await flushPromises();
    expect(view.get(".modal-sub").text()).toContain(
      "matching the current filters",
    );
    await view.get(".run-cleanup-confirm").trigger("click");
    await flushPromises();
    expect(api.force).toHaveBeenCalledOnce();
    expect(api.force.mock.calls[0]![0]).toEqual({
      projectId: "p1",
      status: "failed",
      q: "release",
      after: "2026-10-01T00:00:00.000Z",
    });
    expect(api.cleanup).not.toHaveBeenCalled();
  });
});
