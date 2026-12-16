import { create } from "@bufbuild/protobuf";
import { exportGroundTruth, getAnnotationPage } from "../api/annotations";
import { createAPIKey, createProviderSecret, deleteAPIKey, deleteProviderSecret, getAuthMe, listAPIKeys, listProviderSecrets, logout, type APIKeyRecord, type GetAuthMeResponse, type ProviderSecretRecord } from "../api/auth";
import { createContext, getContextMetrics, getModelCatalog, listContexts, type ContextMetrics } from "../api/context";
import { subscribeToEvents } from "../api/events";
import { deleteItem, getItem, getItemExportSnapshot, importManifest, listItemProviderCallAudits, listItems, prepareItemExport, setItemDocumentType, UploadBatchCancellationError, uploadItemImages } from "../api/items";
import { processImageURL, reprocessItemImage } from "../api/processing";
import { createTranscriptionJob, getTranscriptionQueue, listTranscriptionJobPage, setTranscriptionPaused, type TranscriptionJobSummary } from "../api/transcription";
import { addWorkspaceMember, createWorkspace, deleteWorkspaceMember, listWorkspaceMembers, listWorkspaces, updateWorkspace, updateWorkspaceMember } from "../api/workspaces";
import { applyWorkspaceToLocation, getCurrentWorkspaceId, setCurrentWorkspaceId, syncWorkspaceSelectionFromLocation, workspaceAwarePath } from "../lib/workspace";
import { mapConcurrent } from "../lib/async";
import { html, setHTML, uint64ToString, type TrustedHTML } from "../lib/util";
import type { AnnotationExportFormat } from "../proto/scribe/v1/annotation_pb";
import { ContextSchema, type Context, type GetModelCatalogResponse } from "../proto/scribe/v1/context_pb";
import { UploadBatchFileStatus, type ItemSummary } from "../proto/scribe/v1/item_pb";
import type { TranscriptionQueueSummary } from "../proto/scribe/v1/transcription_pb";
import type { WorkspaceAccess, WorkspaceMember } from "../proto/scribe/v1/workspace_pb";
import { avatar, buttons, canAdminWorkspace, canWriteWorkspace, card, contextOptions, currentWorkspace, currentWorkspaceRole, editorHrefForItem, formatDateTime, input, itemExportFormats, loginHref, primary, renderAPIKeys, renderItemActions, renderProviderSecrets, workspaceIdString, type ItemExportActionState } from "./shell_helpers";

type ShellView = "library" | "contexts" | "settings";
type ShellPanel = Exclude<ShellView, "library"> | null;
type LibraryTab = "url" | "single" | "multi" | "manifest";
const libraryTabLabels: Record<LibraryTab, string> = { url: "Image URL", single: "Upload image or PDF", multi: "Upload batch", manifest: "IIIF manifest" };
const itemPageSize = 50;
const loadMoreErrorPrefix = "More items could not be loaded:";
interface ShellState {
  auth: GetAuthMeResponse | null;
  authError: string;
  dataError: string;
  panel: ShellPanel;
  search: string;
  activeLibraryTab: LibraryTab;
  workspaces: WorkspaceAccess[];
  currentWorkspaceId: string;
  items: ItemSummary[];
  itemsWorkspaceId: string;
  itemsQuery: string;
  itemsNextPageToken: string;
  itemsLoadingMore: boolean;
  contexts: Context[];
  modelCatalog: GetModelCatalogResponse | null;
  contextMetrics: Map<string, ContextMetrics>;
  providerSecrets: ProviderSecretRecord[];
  apiKeys: APIKeyRecord[];
  members: WorkspaceMember[];
  itemExports: Map<string, ItemExportActionState>;
  queue: TranscriptionQueueSummary | null;
}
export async function renderShell(app: HTMLElement, initialView: ShellView): Promise<void> {
  syncWorkspaceSelectionFromLocation();
  const state: ShellState = {
    auth: null,
    authError: "",
    dataError: "",
    panel: initialView === "library" ? null : initialView,
    search: "",
    activeLibraryTab: "url",
    workspaces: [],
    currentWorkspaceId: getCurrentWorkspaceId(),
    items: [],
    itemsWorkspaceId: "",
    itemsQuery: "",
    itemsNextPageToken: "",
    itemsLoadingMore: false,
    contexts: [],
    modelCatalog: null,
    contextMetrics: new Map(),
    providerSecrets: [],
    apiKeys: [],
    members: [],
    itemExports: new Map(),
    queue: null,
  };
  let itemListGeneration = 0;
  let itemSearchTimer: number | undefined;
  let itemListAbortController: AbortController | undefined;
  // This controller must outlive a render pass. Event-driven library refreshes
  // replace the form DOM while an upload is active; keeping it inside
  // bindLibraryActions would make the newly rendered Cancel button a no-op.
  let activeMultiUpload: AbortController | undefined;
  let activeSingleUpload: AbortController | undefined;
  let processingImageURL = false;
  let drawerReturnFocus: HTMLElement | null = null;
  let modalReturnFocus: HTMLElement | null = null;
  let apiKeyDialogReturnFocus: HTMLElement | null = null;
  let uploadDialogReturnFocus: HTMLElement | null = null;
  let oneTimeAPIKey = "";
  let apiKeyCreatePending = false;
  let apiKeyCreateStatus = "";
  let apiKeyCreateGeneration = 0;
  let apiKeyCopyGeneration = 0;
  let modalLoadGeneration = 0;
  let contextMetricsGeneration = 0;
  let settingsDataGeneration = 0;
  let workspaceEventRefreshRunning = false;
  let workspaceEventRefreshPending = false;
  let disposed = false;
  let queueGeneration = 0;
  let processingControlBusy = false;
  let processingControlError = "";
  let failedJobs: TranscriptionJobSummary[] | null = null;
  let failedAvailable = false;
  let failedCheckGeneration = 0;
  let failedNextPage = "";
  let failedLoading = false;
  let failedError = "";
  let failedGeneration = 0;
  // Watches the sentinel below the item cards; replaced on every library render.
  let itemScrollObserver: IntersectionObserver | undefined;

  async function refreshQueue(): Promise<void> {
    const generation = ++queueGeneration;
    const workspaceID = state.currentWorkspaceId;
    const queue = state.auth?.authenticated ? await getTranscriptionQueue().catch(() => null) : null;
    if (disposed || generation !== queueGeneration || workspaceID !== state.currentWorkspaceId) return;
    state.queue = queue;
    renderQueue();
  }

  function renderQueue(): void {
    const target = document.getElementById("transcription-queue");
    if (!target) return;
    const queue = state.queue;
    setHTML(target, queue ? html`
      <h2 class="text-lg font-semibold">Transcription</h2>
      <div class="mt-3 rounded-md bg-muted px-4 py-3"><p class="text-3xl font-semibold">${queue.transcribedPages.toLocaleString()}</p><p class="text-sm text-muted-foreground">Pages transcribed</p></div>
      <h3 class="mt-4 text-sm font-medium">Queue</h3>
      <div class="mt-2 grid grid-cols-3 gap-3">
        <div><p class="text-2xl font-semibold">${queue.itemsWithWaitingPages.toString()}</p><p class="text-xs text-muted-foreground">Items with waiting pages</p></div>
        <div><p class="text-2xl font-semibold">${queue.waitingPages.toString()}</p><p class="text-xs text-muted-foreground">Pages waiting for a worker</p></div>
        <div><p class="text-2xl font-semibold">${queue.processingPages.toString()}</p><p class="text-xs text-muted-foreground">Pages processing</p></div>
      </div>
      <p class="mt-3 text-xs text-muted-foreground">Counts queued transcription jobs in this workspace, including retries. Pages still being ingested or segmented are not included. Pages transcribed counts pages with OCR text, including hOCR imports.</p>
      ${state.auth?.user?.isAdmin ? html`<div class="mt-3"><button id="processing-control" type="button" class="${buttons}"${processingControlBusy ? " disabled" : ""}>${queue.processingPaused ? "Resume transcription" : "Stop all transcription"}</button><p class="mt-1 text-xs text-muted-foreground">${queue.processingPaused ? "Transcription is paused across all workspaces." : "Stops workers and cancels pending and running transcription jobs across all workspaces."}</p><p role="status">${processingControlError}</p></div>` : ""}
    ` : html`<h2 class="text-lg font-semibold">Transcription</h2><p class="mt-2 text-sm text-muted-foreground">Transcription status unavailable.</p>`);
    const section = document.createElement("div");
    setHTML(section, failedAvailable || failedJobs !== null ? html`<div class="mt-4 border-t border-border pt-3"><button id="failed-toggle" class="${buttons}" type="button" aria-expanded="${failedJobs !== null}">${failedJobs === null ? "Show failed jobs" : "Hide failed jobs"}</button>
      ${failedJobs !== null ? html`<p class="mt-2 text-sm" role="status">${failedError || (failedLoading ? "Loading…" : failedJobs.length ? "" : "No failed jobs.")}</p><ul class="mt-2 grid gap-2">${failedJobs.map((job) => html`<li class="rounded border border-border p-2 text-sm"><p>Page ${job.itemImageId.toString()} · ${job.errorMessage || "Transcription failed"}</p>${canWriteWorkspace(state) ? html`<button type="button" class="${buttons} mt-2" data-retry-job="${job.id.toString()}"${failedLoading ? " disabled" : ""}>Retry</button>` : ""}</li>`)}</ul>${failedNextPage ? html`<button id="failed-more" class="${buttons} mt-2" type="button"${failedLoading ? " disabled" : ""}>Load more failures</button>` : ""}` : ""}</div>` : html``);
    target.append(section);
    target.querySelector<HTMLButtonElement>("#processing-control")?.addEventListener("click", async () => {
      if (processingControlBusy || !state.queue) return;
      const pause = !state.queue.processingPaused;
      if (pause && !window.confirm("Stop transcription and cancel all pending and running jobs across all workspaces?")) return;
      processingControlBusy = true; processingControlError = ""; renderQueue();
      try { await setTranscriptionPaused(pause); await refreshQueue(); }
      catch { processingControlError = "Could not update transcription processing. Refresh and try again."; }
      finally { processingControlBusy = false; renderQueue(); }
    });
    section.querySelector("#failed-toggle")?.addEventListener("click", () => {
      if (failedJobs !== null) { failedGeneration++; failedJobs = null; failedNextPage = ""; failedLoading = false; failedError = ""; renderQueue(); }
      else { failedJobs = []; void loadFailedJobs(); }
    });
    section.querySelector("#failed-more")?.addEventListener("click", () => void loadFailedJobs(failedNextPage));
    section.querySelectorAll<HTMLButtonElement>("[data-retry-job]").forEach((button) => button.addEventListener("click", async () => {
      const job = failedJobs?.find((entry) => entry.id.toString() === button.dataset.retryJob);
      if (!job || failedLoading) return;
      if (!job.contextId) { failedError = "Retry unavailable: the original context no longer exists."; renderQueue(); return; }
      const generation = failedGeneration;
      failedLoading = true; failedError = ""; renderQueue();
      try {
        await createTranscriptionJob(job.itemImageId, job.contextId, true);
        if (generation !== failedGeneration) return;
        failedJobs = (failedJobs ?? []).filter((entry) => entry.itemImageId !== job.itemImageId);
        void checkFailedJobs();
        failedError = `Retry started for page ${job.itemImageId}.`;
        void refreshQueue();
      } catch (error) {
        if (generation !== failedGeneration) return;
        failedError = `Retry failed: ${String(error)}`;
      } finally {
        if (generation === failedGeneration) { failedLoading = false; renderQueue(); }
      }
    }));
  }

  async function checkFailedJobs(): Promise<void> {
    const generation = ++failedCheckGeneration;
    const workspaceID = state.currentWorkspaceId;
    try {
      const page = await listTranscriptionJobPage(0n, 1, "", true);
      if (generation !== failedCheckGeneration || workspaceID !== state.currentWorkspaceId || disposed) return;
      failedAvailable = page.jobs.length > 0;
      renderQueue();
    } catch {
      if (generation === failedCheckGeneration && workspaceID === state.currentWorkspaceId && !disposed) {
        failedAvailable = false;
        renderQueue();
      }
    }
  }

  async function loadFailedJobs(token = ""): Promise<void> {
    if (failedLoading) return;
    const generation = ++failedGeneration;
    const workspaceID = state.currentWorkspaceId;
    failedLoading = true; failedError = ""; renderQueue();
    try {
      const page = await listTranscriptionJobPage(0n, 50, token, true);
      if (generation !== failedGeneration || workspaceID !== state.currentWorkspaceId || disposed) return;
      failedJobs = token ? [...(failedJobs ?? []), ...page.jobs] : page.jobs;
      failedNextPage = page.nextPageToken;
    } catch (error) {
      if (generation === failedGeneration) failedError = `Could not load failures: ${String(error)}`;
    } finally {
      if (generation === failedGeneration) { failedLoading = false; renderQueue(); }
    }
  }

  setHTML(app, html`
    <div class="min-h-screen text-foreground">
      <header id="shell-topbar" class="sticky top-0 z-20 border-b border-border bg-background/95 px-6 py-3 backdrop-blur"></header>
      <main id="shell-content" class="bg-background px-6 py-8"></main>
      <div id="shell-account-fab" class="fixed bottom-4 right-4 z-30"></div>
      <div id="shell-drawer-backdrop" class="fixed inset-0 z-40 hidden bg-foreground/20"></div>
      <aside id="shell-drawer" aria-hidden="true" aria-modal="true" role="dialog" class="fixed bottom-0 right-0 top-0 z-50 w-full max-w-[680px] translate-x-full overflow-y-auto border-l border-border bg-background px-6 py-5 shadow-lg transition-transform motion-reduce:transition-none"></aside>
      <div id="shell-modal" aria-hidden="true" aria-labelledby="shell-modal-heading" aria-modal="true" role="dialog" class="fixed inset-0 z-50 hidden items-center justify-center bg-foreground/20 p-4">
        <div class="${card} max-h-[85vh] w-full max-w-4xl overflow-y-auto" tabindex="-1">
          <div class="flex items-center justify-between gap-4">
            <div><h2 id="shell-modal-heading" class="text-lg font-semibold">Item logs</h2><p id="shell-modal-title" class="text-xs text-muted-foreground"></p></div>
            <button id="shell-modal-close" class="${buttons}" type="button">Close</button>
          </div>
          <div id="shell-modal-body" class="mt-5"></div>
        </div>
      </div>
      <div id="shell-api-key-dialog" aria-hidden="true" aria-labelledby="shell-api-key-heading" aria-describedby="shell-api-key-description" aria-modal="true" role="dialog" class="fixed inset-0 z-[60] hidden items-center justify-center bg-foreground/20 p-4">
        <div class="${card} w-full max-w-xl" tabindex="-1">
          <h2 id="shell-api-key-heading" class="text-lg font-semibold">Copy workspace token</h2>
          <p id="shell-api-key-description" class="mt-2 text-sm text-muted-foreground">This token is shown only once. Copy it before closing this dialog.</p>
          <label for="shell-api-key-value" class="mt-5 block text-sm font-medium">Workspace token</label>
          <textarea id="shell-api-key-value" aria-label="Workspace token" autocomplete="off" class="${input} mt-2 min-h-24 resize-y font-mono text-xs" readonly spellcheck="false" wrap="off"></textarea>
          <p id="shell-api-key-copy-status" role="status" aria-live="polite" class="mt-2 min-h-5 text-sm text-muted-foreground"></p>
          <div class="mt-5 flex flex-wrap justify-end gap-2">
            <button id="shell-api-key-copy" class="${primary}" type="button">Copy token</button>
            <button id="shell-api-key-done" class="${buttons}" type="button">Done</button>
          </div>
        </div>
      </div>
      <div id="shell-upload-dialog" aria-hidden="true" aria-labelledby="shell-upload-heading" aria-modal="true" role="dialog" class="fixed inset-0 z-[60] hidden items-center justify-center bg-foreground/20 p-4">
        <div class="${card} w-full max-w-md" tabindex="-1">
          <div class="flex items-start gap-3">
            <span id="shell-upload-spinner" aria-hidden="true" class="mt-1 size-5 shrink-0 animate-spin rounded-full border-2 border-muted-foreground/30 border-t-primary motion-reduce:animate-none"></span>
            <div class="min-w-0 flex-1">
              <h2 id="shell-upload-heading" class="text-lg font-semibold">Uploading and processing</h2>
              <p id="shell-upload-filename" class="mt-1 truncate text-sm text-muted-foreground"></p>
              <p id="shell-upload-status" role="status" aria-live="polite" class="mt-4 text-sm">Preparing file…</p>
            </div>
          </div>
          <div class="mt-5 flex justify-end"><button id="shell-upload-cancel" class="${buttons}" type="button">Cancel upload</button></div>
        </div>
      </div>
    </div>
  `);

  const topbar = document.getElementById("shell-topbar") as HTMLElement;
  const content = document.getElementById("shell-content") as HTMLElement;
  const drawer = document.getElementById("shell-drawer") as HTMLDivElement;
  const backdrop = document.getElementById("shell-drawer-backdrop") as HTMLDivElement;
  const accountFab = document.getElementById("shell-account-fab") as HTMLDivElement;
  const modal = document.getElementById("shell-modal") as HTMLDivElement;
  const modalTitle = document.getElementById("shell-modal-title") as HTMLParagraphElement;
  const modalBody = document.getElementById("shell-modal-body") as HTMLDivElement;
  const apiKeyDialog = document.getElementById("shell-api-key-dialog") as HTMLDivElement;
  const apiKeyValue = document.getElementById("shell-api-key-value") as HTMLTextAreaElement;
  const apiKeyCopyStatus = document.getElementById("shell-api-key-copy-status") as HTMLParagraphElement;
  const uploadDialog = document.getElementById("shell-upload-dialog") as HTMLDivElement;
  const uploadFilename = document.getElementById("shell-upload-filename") as HTMLParagraphElement;
  const uploadStatus = document.getElementById("shell-upload-status") as HTMLParagraphElement;
  const uploadSpinner = document.getElementById("shell-upload-spinner") as HTMLSpanElement;
  const uploadCancel = document.getElementById("shell-upload-cancel") as HTMLButtonElement;

  function syncDialogInertness(): void {
    const modalOpen = !modal.classList.contains("hidden");
    const apiKeyOpen = !apiKeyDialog.classList.contains("hidden");
    const uploadOpen = !uploadDialog.classList.contains("hidden");
    const drawerOpen = state.panel !== null;
    for (const element of [topbar, content, accountFab]) {
      element.inert = uploadOpen || modalOpen || apiKeyOpen || drawerOpen;
    }
    drawer.inert = uploadOpen || modalOpen || apiKeyOpen;
    modal.inert = uploadOpen || apiKeyOpen || !modalOpen;
    apiKeyDialog.inert = uploadOpen || !apiKeyOpen;
    uploadDialog.inert = !uploadOpen;
  }

  function syncAPIKeyCreationUI(): void {
    const form = document.getElementById("settings-api-key-form") as HTMLFormElement | null;
    const blocked = apiKeyCreatePending || oneTimeAPIKey !== "";
    form?.setAttribute("aria-busy", apiKeyCreatePending ? "true" : "false");
    form?.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLButtonElement>("input, select, button")
      .forEach((control) => { control.disabled = blocked; });
    const submit = form?.querySelector<HTMLButtonElement>('button[type="submit"]');
    if (submit) submit.textContent = apiKeyCreatePending ? "Creating…" : "Create key";
    const status = document.getElementById("settings-api-key-status");
    if (status) status.textContent = apiKeyCreateStatus;
  }

  function invalidatePendingAPIKeyCreation(): void {
    apiKeyCreateGeneration++;
    if (!apiKeyCreatePending) return;
    apiKeyCreatePending = false;
    apiKeyCreateStatus = "";
    syncAPIKeyCreationUI();
  }

  function selectCurrentWorkspace(workspaceId: string | number | bigint | null | undefined): string {
    const nextWorkspaceId = applyWorkspaceToLocation(workspaceId);
    if (nextWorkspaceId !== state.currentWorkspaceId) {
      failedGeneration++; failedCheckGeneration++; failedAvailable = false; failedJobs = null; failedNextPage = ""; failedLoading = false; failedError = "";
      invalidatePendingAPIKeyCreation();
      state.queue = null;
    }
    state.currentWorkspaceId = nextWorkspaceId;
    return nextWorkspaceId;
  }

  function openAPIKeyDialog(key: string, returnFocus: HTMLElement | null): void {
    apiKeyCopyGeneration++;
    oneTimeAPIKey = key;
    apiKeyDialogReturnFocus = returnFocus;
    apiKeyValue.value = key;
    apiKeyCopyStatus.textContent = "";
    apiKeyDialog.classList.remove("hidden");
    apiKeyDialog.classList.add("flex");
    apiKeyDialog.setAttribute("aria-hidden", "false");
    syncAPIKeyCreationUI();
    syncDialogInertness();
    apiKeyValue.focus({ preventScroll: true });
    apiKeyValue.select();
  }

  function closeAPIKeyDialog({ restoreFocus = true } = {}): void {
    apiKeyCopyGeneration++;
    oneTimeAPIKey = "";
    apiKeyValue.value = "";
    apiKeyCopyStatus.textContent = "";
    apiKeyDialog.classList.add("hidden");
    apiKeyDialog.classList.remove("flex");
    apiKeyDialog.setAttribute("aria-hidden", "true");
    syncAPIKeyCreationUI();
    syncDialogInertness();
    if (restoreFocus) {
      const focusTarget = apiKeyDialogReturnFocus?.isConnected
        ? apiKeyDialogReturnFocus
        : document.getElementById("settings-api-key-name") ?? document.getElementById("shell-account-button");
      focusTarget?.focus({ preventScroll: true });
    }
    apiKeyDialogReturnFocus = null;
  }

  async function copyOneTimeAPIKey(): Promise<void> {
    if (!oneTimeAPIKey) return;
    const key = oneTimeAPIKey;
    const generation = ++apiKeyCopyGeneration;
    const copyIsCurrent = () => !disposed
      && generation === apiKeyCopyGeneration
      && oneTimeAPIKey === key
      && !apiKeyDialog.classList.contains("hidden");
    try {
      if (!navigator.clipboard?.writeText) throw new Error("clipboard unavailable");
      await navigator.clipboard.writeText(key);
      if (!copyIsCurrent()) return;
      apiKeyCopyStatus.textContent = "Copied to clipboard.";
    } catch {
      if (!copyIsCurrent()) return;
      apiKeyValue.focus({ preventScroll: true });
      apiKeyValue.select();
      apiKeyCopyStatus.textContent = "Automatic copy is unavailable. Press Ctrl+C or Command+C to copy the selected token.";
    }
  }

  function openSingleUploadDialog(filename: string, returnFocus?: HTMLElement | null): void {
    uploadDialogReturnFocus = returnFocus
      ?? (document.activeElement instanceof HTMLElement ? document.activeElement : null);
    uploadFilename.textContent = filename;
    uploadStatus.textContent = "Preparing file…";
    uploadSpinner.classList.remove("hidden");
    uploadCancel.textContent = "Cancel upload";
    uploadDialog.classList.remove("hidden");
    uploadDialog.classList.add("flex");
    uploadDialog.setAttribute("aria-hidden", "false");
    syncDialogInertness();
    uploadCancel.focus({ preventScroll: true });
  }

  function showSingleUploadResult(message: string): void {
    uploadStatus.textContent = message;
    uploadSpinner.classList.add("hidden");
    uploadCancel.textContent = "Close";
    uploadCancel.focus({ preventScroll: true });
  }

  function closeSingleUploadDialog(): void {
    if (activeSingleUpload) return;
    const fileInput = document.getElementById("library-single-file") as HTMLInputElement | null;
    if (fileInput) fileInput.value = "";
    uploadDialog.classList.add("hidden");
    uploadDialog.classList.remove("flex");
    uploadDialog.setAttribute("aria-hidden", "true");
    syncDialogInertness();
    const focusTarget = uploadDialogReturnFocus?.isConnected
      ? uploadDialogReturnFocus
      : fileInput ?? document.getElementById("library-refresh");
    focusTarget?.focus({ preventScroll: true });
    uploadDialogReturnFocus = null;
  }

  const selectedContextId = () => {
    const select = document.getElementById("library-context-select") as HTMLSelectElement | null;
    return select?.value ? BigInt(select.value) : 0n;
  };
  const listItemPage = (query: string, pageToken = "", signal?: AbortSignal) => listItems({
    pageSize: itemPageSize,
    ...(pageToken ? { pageToken } : {}),
    ...(query ? { query } : {}),
    signal,
  });
  async function refreshAuth() {
    try {
      state.auth = await getAuthMe();
      state.authError = "";
      const desired = state.currentWorkspaceId || `${state.auth.user?.defaultWorkspaceId ?? state.auth.workspace?.id ?? ""}`;
      if (state.auth.authenticated && desired) state.currentWorkspaceId = setCurrentWorkspaceId(desired);
    } catch (error) {
      state.auth = null;
      state.authError = String(error);
    }
  }

  async function refreshWorkspaces(): Promise<void> {
    if (!state.auth?.authenticated) {
      state.workspaces = [];
      return;
    }
    state.workspaces = await listWorkspaces().catch((error) => {
      state.dataError = `Workspace data could not be loaded: ${String(error)}`;
      return [] as WorkspaceAccess[];
    });
    const ids = new Set(state.workspaces.map((entry) => uint64ToString(entry.workspace?.id ?? 0n)));
    if (!ids.has(state.currentWorkspaceId)) selectCurrentWorkspace(workspaceIdString(state.workspaces[0]?.workspace?.id));
  }

  async function refreshMembers() {
    if (!state.currentWorkspaceId || !state.auth?.authenticated) {
      state.members = [];
      return;
    }
    state.members = (await listWorkspaceMembers(state.currentWorkspaceId).catch(() => ({ members: [] as WorkspaceMember[] }))).members;
  }

  async function refreshWorkspaceScopedData() {
    const refreshGeneration = ++itemListGeneration;
    itemListAbortController?.abort();
    const listController = new AbortController();
    itemListAbortController = listController;
    if (!state.auth?.authenticated) {
      state.items = [];
      state.itemsWorkspaceId = "";
      state.itemsQuery = "";
      state.itemsNextPageToken = "";
      state.itemsLoadingMore = false;
      state.contexts = [];
      state.modelCatalog = null;
      state.members = [];
      state.providerSecrets = [];
      state.apiKeys = [];
      if (itemListAbortController === listController) itemListAbortController = undefined;
      return;
    }
    const workspaceID = state.currentWorkspaceId;
    const query = state.search.trim();
    if (state.itemsWorkspaceId !== workspaceID || state.itemsQuery !== query) {
      state.items = [];
      state.itemsWorkspaceId = workspaceID;
      state.itemsQuery = query;
      state.itemsNextPageToken = "";
      state.itemsLoadingMore = false;
    }
    void refreshQueue();
    void checkFailedJobs();
    const [items, contexts, catalog] = await Promise.allSettled([listItemPage(query, "", listController.signal), listContexts(), getModelCatalog()]);
    if (refreshGeneration !== itemListGeneration) return;
    if (itemListAbortController === listController) itemListAbortController = undefined;
    state.items = items.status === "fulfilled" ? items.value.items : [];
    state.itemsNextPageToken = items.status === "fulfilled" ? items.value.nextPageToken : "";
    state.itemsLoadingMore = false;
    state.contexts = contexts.status === "fulfilled" ? [...contexts.value].sort((a, b) => Number(b.isDefault) - Number(a.isDefault) || (a.name || "").localeCompare(b.name || "")) : [];
    state.modelCatalog = catalog.status === "fulfilled" ? catalog.value : null;
    state.dataError = [items, contexts, catalog].some((result) => result.status === "rejected") ? "Some workspace data could not be loaded." : "";
    await refreshMembers();
  }

  async function refreshAfterWorkspaceEvent(): Promise<void> {
    if (disposed) return;
    if (workspaceEventRefreshRunning) {
      workspaceEventRefreshPending = true;
      return;
    }
    workspaceEventRefreshRunning = true;
    try {
      do {
        workspaceEventRefreshPending = false;
        await refreshWorkspaceScopedData();
        if (disposed) return;
        if (state.panel) await ensurePanelData(state.panel);
        if (disposed) return;
        renderAll();
      } while (workspaceEventRefreshPending && !disposed);
    } finally {
      workspaceEventRefreshRunning = false;
    }
  }

  async function loadMoreItems(): Promise<void> {
    if (!state.itemsNextPageToken || state.itemsLoadingMore) return;
    const pageToken = state.itemsNextPageToken;
    const pageGeneration = itemListGeneration;
    const workspaceID = state.currentWorkspaceId;
    const query = state.itemsQuery;
    state.itemsLoadingMore = true;
    itemListAbortController?.abort();
    const listController = new AbortController();
    itemListAbortController = listController;
    renderAll();
    try {
      const page = await listItemPage(query, pageToken, listController.signal);
      if (pageGeneration !== itemListGeneration || workspaceID !== state.currentWorkspaceId) return;
      const existing = new Set(state.items.map((item) => item.id));
      state.items.push(...page.items.filter((item) => !existing.has(item.id)));
      state.itemsNextPageToken = page.nextPageToken;
      if (state.dataError.startsWith(loadMoreErrorPrefix)) state.dataError = "";
    } catch (error) {
      if (pageGeneration === itemListGeneration && workspaceID === state.currentWorkspaceId) {
        state.dataError = `${loadMoreErrorPrefix} ${String(error)}`;
      }
    } finally {
      if (pageGeneration === itemListGeneration && workspaceID === state.currentWorkspaceId) {
        state.itemsLoadingMore = false;
        if (itemListAbortController === listController) itemListAbortController = undefined;
        renderAll();
      }
    }
  }

  async function refreshContextMetrics() {
    const generation = ++contextMetricsGeneration;
    const workspaceID = state.currentWorkspaceId;
    const contexts = [...state.contexts];
    const metrics = await mapConcurrent(contexts, 4, (ctx) => getContextMetrics(ctx.id.toString()).catch(() => undefined));
    if (generation !== contextMetricsGeneration || workspaceID !== state.currentWorkspaceId) return;
    state.contextMetrics = new Map(metrics.flatMap((metric) => metric ? [[metric.contextId.toString(), metric] as const] : []));
  }

  async function refreshSettingsData(): Promise<"updated" | "failed" | "stale"> {
    if (!state.auth?.authenticated) return "stale";
    const generation = ++settingsDataGeneration;
    const workspaceID = state.currentWorkspaceId;
    const [secrets, keys] = await Promise.allSettled([
      listProviderSecrets(),
      canAdminWorkspace(state) ? listAPIKeys() : Promise.resolve([] as APIKeyRecord[]),
    ]);
    if (generation !== settingsDataGeneration || workspaceID !== state.currentWorkspaceId) return "stale";
    state.providerSecrets = secrets.status === "fulfilled" ? secrets.value : [];
    state.apiKeys = keys.status === "fulfilled" ? keys.value : [];
    return secrets.status === "fulfilled" && keys.status === "fulfilled" ? "updated" : "failed";
  }

  async function ensurePanelData(panel: ShellPanel) {
    if (panel === "contexts") await refreshContextMetrics();
    if (panel === "settings") await refreshSettingsData();
  }

  async function openPanel(panel: ShellPanel) {
    const opening = panel !== null && state.panel === null;
    const closing = panel === null && state.panel !== null;
    if (opening) {
      drawerReturnFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    }
    state.panel = panel;
    if (panel) await ensurePanelData(panel);
    renderAll();
    if (panel) {
      (document.getElementById("shell-panel-close") as HTMLButtonElement | null)
        ?.focus({ preventScroll: true });
    } else if (closing) {
      drawerReturnFocus?.focus({ preventScroll: true });
      drawerReturnFocus = null;
    }
  }

  function renderTopbar() {
    const authenticated = Boolean(state.auth?.authenticated);
    setHTML(topbar, html`
      <div class="mx-auto flex max-w-7xl flex-wrap items-center gap-x-6 gap-y-3">
        <a href="${workspaceAwarePath("/")}" class="text-xl font-semibold tracking-tight">Scribe</a>
        ${authenticated ? html`
          <div class="flex items-center gap-2">
            <label class="sr-only" for="shell-workspace-select">Workspace</label>
            <select id="shell-workspace-select" aria-label="Select workspace" class="${input} w-56">${state.workspaces.map((entry) => {
              const id = uint64ToString(entry.workspace?.id ?? 0n);
              return html`<option value="${id}"${id === state.currentWorkspaceId ? " selected" : ""}>${entry.workspace?.name || "Workspace"}</option>`;
            })}</select>
            <button id="shell-create-workspace" class="${buttons} min-w-40 shrink-0 justify-center whitespace-nowrap" type="button">New workspace</button>
          </div>
        ` : ""}
        <button id="shell-contexts-button" class="${buttons} ml-auto" type="button">Contexts</button>
      </div>
    `);
    document.getElementById("shell-contexts-button")?.addEventListener("click", () => void openPanel("contexts"));
    document.getElementById("shell-workspace-select")?.addEventListener("change", async (event) => {
      selectCurrentWorkspace((event.target as HTMLSelectElement).value);
      await refreshWorkspaceScopedData();
      if (state.panel) await ensurePanelData(state.panel);
      renderAll();
    });
    document.getElementById("shell-create-workspace")?.addEventListener("click", async () => {
      const name = window.prompt("New workspace name")?.trim();
      if (!name) return;
      const created = await createWorkspace(name);
      await refreshWorkspaces();
      selectCurrentWorkspace(workspaceIdString(created.workspace?.id));
      await refreshWorkspaceScopedData();
      renderAll();
    });
  }

  function renderItemCard(item: ItemSummary): TrustedHTML {
    const openHref = editorHrefForItem(item);
    const name = item.name.trim();
    const title = item.title.trim() || name || item.id;
    const pages = item.imageCount === 1n ? "1 page" : `${item.imageCount.toString()} pages`;
    const placeholder = html`<span class="flex h-full w-full items-center justify-center text-sm text-muted-foreground">No preview</span>`;
    const thumbnail = item.thumbnailUrl
      ? html`<img data-item-thumbnail src="${item.thumbnailUrl}" alt="" loading="lazy" decoding="async" class="h-full w-full object-cover object-top" />`
      : placeholder;
    return html`
      <article data-item-card="${item.id}" class="flex flex-col rounded-lg border bg-card text-card-foreground shadow-xs">
        ${openHref
          ? html`<a href="${openHref}" tabindex="-1" aria-hidden="true" class="block aspect-[4/3] overflow-hidden rounded-t-lg bg-muted">${thumbnail}</a>`
          : html`<div class="aspect-[4/3] overflow-hidden rounded-t-lg bg-muted">${thumbnail}</div>`}
        <div class="flex flex-1 flex-col gap-1 p-4">
          <h3 class="line-clamp-2 font-semibold leading-snug" title="${title}">${openHref ? html`<a href="${openHref}" class="hover:underline">${title}</a>` : title}</h3>
          ${name && name !== title ? html`<p class="truncate text-sm">${/^\d+$/.test(name) ? html`<a class="underline" href="https://preserve.lehigh.edu/node/${name}">${name}</a>` : name}</p>` : ""}
          <p class="text-xs text-muted-foreground">${item.sourceType} · ${pages} · ${formatDateTime(item.createdAt)}</p>
          <div class="mt-auto">${renderItemActions(item, state.itemExports.get(item.id))}</div>
        </div>
      </article>
    `;
  }

  // Infinite scroll: a sentinel loads the next page as it nears the viewport.
  // After a failed page, or without IntersectionObserver, a button stays as the
  // explicit retry so a persistent error cannot loop requests.
  function renderLoadMoreTrigger(): TrustedHTML {
    const failed = state.dataError.startsWith(loadMoreErrorPrefix);
    if (failed || !("IntersectionObserver" in window)) {
      return html`<div class="mt-6 flex justify-center"><button id="library-load-more" class="${buttons}" type="button"${state.itemsLoadingMore ? " disabled" : ""}>${state.itemsLoadingMore ? "Loading…" : failed ? "Retry loading items" : "Load more"}</button></div>`;
    }
    return html`<div id="library-scroll-sentinel" class="mt-6 flex justify-center text-sm text-muted-foreground" aria-live="polite">${state.itemsLoadingMore ? "Loading more items…" : ""}</div>`;
  }

  function renderLibrary() {
    itemScrollObserver?.disconnect();
    itemScrollObserver = undefined;
    if (!state.auth?.authenticated) {
      setHTML(content, html`<section class="mx-auto max-w-2xl py-16 text-center"><h2 class="text-4xl font-semibold">Create annotations with your workspace</h2>${state.authError ? html`<p class="mt-4 text-sm text-muted-foreground">${state.authError}</p>` : ""}<a href="${loginHref(state.auth)}" class="${primary} mt-8">Sign in with Google</a></section>`);
      return;
    }
    // Search re-renders the library; keep the caret where the user is typing.
    const previousSearch = document.getElementById("library-search") as HTMLInputElement | null;
    const searchSelection = previousSearch !== null && document.activeElement === previousSearch ? {
      direction: previousSearch.selectionDirection,
      end: previousSearch.selectionEnd,
      start: previousSearch.selectionStart,
    } : null;
    const items = state.items;
    setHTML(content, html`
      <div class="mx-auto max-w-7xl">
        ${state.dataError ? html`<div class="mb-4 rounded-md border border-destructive/30 bg-destructive/10 px-4 py-3 text-sm text-destructive">${state.dataError}</div>` : ""}
        <div class="grid gap-6 lg:grid-cols-3">
          <section class="${card} lg:col-span-2" aria-labelledby="library-new-heading">
            <div class="flex flex-wrap items-center justify-between gap-3">
              <h2 id="library-new-heading" class="text-lg font-semibold">New annotation</h2>
              <div class="flex flex-wrap gap-1 rounded-md bg-muted p-1">${(["url", "single", "multi", "manifest"] as LibraryTab[]).map((tab) => html`<button data-library-tab="${tab}" aria-pressed="${tab === state.activeLibraryTab ? "true" : "false"}" class="${tab === state.activeLibraryTab ? "rounded bg-background px-3 py-1 text-sm font-medium shadow-xs" : "rounded px-3 py-1 text-sm text-muted-foreground hover:text-foreground"}" type="button">${libraryTabLabels[tab]}</button>`)}</div>
            </div>
            <div class="mt-4 flex flex-wrap items-center gap-3"><label for="library-context-select" class="text-sm">Context</label><select id="library-context-select" class="${input} max-w-xs"><option value="0">Default</option>${contextOptions(state.contexts)}</select></div>
            <form id="library-form-url" class="${state.activeLibraryTab === "url" ? "mt-4 grid gap-3" : "hidden"}"><input id="library-image-url" aria-label="Image URL" type="url" required class="${input}" placeholder="https://example.org/image.jpg" /><button class="${primary} justify-self-start" type="submit"${processingImageURL ? " disabled" : ""}>${processingImageURL ? "Processing…" : "Process URL"}</button><p id="library-url-status" aria-live="polite" class="text-sm text-muted-foreground"></p></form>
            ${state.activeLibraryTab === "single" || state.activeLibraryTab === "multi" ? html`<p class="mt-3 text-sm text-muted-foreground">Choose images or PDFs up to 100 MiB each. Scribe saves PDF pages as images and leaves the original PDF on your device.</p>` : ""}
            <form id="library-form-single" class="${state.activeLibraryTab === "single" ? "mt-4 grid gap-3" : "hidden"}"><input id="library-single-file" aria-label="Upload one image or PDF" type="file" class="${input}" /><button class="${primary} justify-self-start" type="submit">Upload and process</button><p id="library-single-status" aria-live="polite" class="text-sm text-muted-foreground"></p></form>
            <form id="library-form-multi" class="${state.activeLibraryTab === "multi" ? "mt-4 grid gap-3" : "hidden"}"><input id="library-multi-files" aria-label="Upload images or PDFs" type="file" multiple class="${input}" /><div class="flex gap-2"><button class="${primary}" type="submit">Upload or resume batch</button><button id="library-multi-cancel" class="${buttons}" type="button">Cancel</button></div><p id="library-multi-status" aria-live="polite" class="text-sm text-muted-foreground"></p></form>
            <form id="library-form-manifest" class="${state.activeLibraryTab === "manifest" ? "mt-4 grid gap-3" : "hidden"}"><input id="library-manifest-url" aria-label="IIIF manifest URL" type="url" required class="${input}" placeholder="https://example.org/manifest.json" /><label class="text-sm"><input type="radio" name="library-manifest-mode" value="import" checked /> Edit imported hOCR directly</label><label class="text-sm"><input type="radio" name="library-manifest-mode" value="reprocess" /> Reprocess imported pages</label><button class="${primary} justify-self-start" type="submit">Ingest manifest</button><p id="library-manifest-status" aria-live="polite" class="text-sm text-muted-foreground"></p></form>
          </section>
          <section id="transcription-queue" class="${card}" aria-label="Transcription"></section>
        </div>
        <section class="mt-10" aria-labelledby="library-items-heading">
          <div class="flex flex-wrap items-center gap-3">
            <h2 id="library-items-heading" class="text-2xl font-semibold">${state.itemsQuery ? "Search results" : "Items"}</h2>
            <label class="sr-only" for="library-search">Search items</label>
            <input id="library-search" type="search" value="${state.search}" placeholder="Search identifiers, titles, OCR text" class="${input} sm:ml-auto sm:w-auto sm:min-w-80 sm:max-w-2xl sm:flex-1" />
            <button id="library-refresh" class="${buttons}" type="button">Refresh</button>
          </div>
          ${items.length === 0
            ? html`<div class="${card} mt-5 text-sm text-muted-foreground">${state.itemsQuery ? "No items match this search." : "No items yet."}</div>`
            : html`<div class="mt-5 grid gap-5 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">${items.map(renderItemCard)}</div>`}
          ${state.itemsNextPageToken ? renderLoadMoreTrigger() : ""}
        </section>
      </div>
    `);
    renderQueue();
    bindLibraryActions();
    const search = document.getElementById("library-search") as HTMLInputElement | null;
    if (search && searchSelection) {
      search.focus({ preventScroll: true });
      if (searchSelection.start !== null && searchSelection.end !== null) {
        search.setSelectionRange(searchSelection.start, searchSelection.end, searchSelection.direction ?? undefined);
      }
    }
  }

  function bindLibraryActions() {
    content.querySelectorAll<HTMLButtonElement>("[data-library-tab]").forEach((button) => button.addEventListener("click", () => {
      state.activeLibraryTab = button.dataset.libraryTab as LibraryTab;
      renderAll();
    }));
    document.getElementById("library-refresh")?.addEventListener("click", async () => {
      await refreshWorkspaceScopedData();
      renderAll();
    });
    document.getElementById("library-load-more")?.addEventListener("click", () => void loadMoreItems());
    const sentinel = document.getElementById("library-scroll-sentinel");
    if (sentinel) {
      itemScrollObserver = new IntersectionObserver((entries) => {
        if (entries.some((entry) => entry.isIntersecting)) void loadMoreItems();
      }, { rootMargin: "600px 0px" });
      itemScrollObserver.observe(sentinel);
    }
    document.getElementById("library-search")?.addEventListener("input", (event) => {
      state.search = (event.target as HTMLInputElement).value;
      if (itemSearchTimer !== undefined) window.clearTimeout(itemSearchTimer);
      itemSearchTimer = window.setTimeout(() => {
        itemSearchTimer = undefined;
        void (async () => {
          await refreshWorkspaceScopedData();
          renderAll();
        })();
      }, 250);
    });
    // Thumbnails come from source servers; a broken one falls back to the placeholder.
    content.querySelectorAll<HTMLImageElement>("[data-item-thumbnail]").forEach((image) => image.addEventListener("error", () => {
      setHTML(image.parentElement!, html`<span class="flex h-full w-full items-center justify-center text-sm text-muted-foreground">No preview</span>`);
    }, { once: true }));
    document.getElementById("library-form-url")?.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (processingImageURL) return;
      const status = document.getElementById("library-url-status") as HTMLParagraphElement;
      const imageUrl = (document.getElementById("library-image-url") as HTMLInputElement).value.trim();
      if (!imageUrl) return;
      processingImageURL = true;
      const button = document.querySelector<HTMLButtonElement>('#library-form-url button[type="submit"]')!;
      button.disabled = true;
      button.textContent = "Processing…";
      try {
        status.textContent = "Processing image and starting automatic transcription…";
        const result = await processImageURL(imageUrl, selectedContextId());
        const itemImageId = uint64ToString(result.itemImageId);
        if (itemImageId && itemImageId !== "0") {
          const params = new URLSearchParams({ itemImageId });
          if (result.itemId) params.set("itemId", result.itemId);
          const jobId = uint64ToString(result.transcriptionJobId);
          if (jobId && jobId !== "0") params.set("jobId", jobId);
          window.location.href = workspaceAwarePath(`/editor?${params.toString()}`);
          return;
        }
        await refreshWorkspaceScopedData();
        renderAll();
      } catch (error) {
        const currentStatus = document.getElementById("library-url-status");
        if (currentStatus) currentStatus.textContent = `Error: ${String(error)}`;
      } finally {
        processingImageURL = false;
        const currentButton = document.querySelector<HTMLButtonElement>('#library-form-url button[type="submit"]');
        if (currentButton) {
          currentButton.disabled = false;
          currentButton.textContent = "Process URL";
        }
      }
    });
    const submitSingleUpload = async () => {
      if (activeSingleUpload) return;
      const status = document.getElementById("library-single-status") as HTMLParagraphElement | null;
      const fileInput = document.getElementById("library-single-file") as HTMLInputElement;
      const file = fileInput.files?.[0];
      if (!file) return;
      const controller = new AbortController();
      activeSingleUpload = controller;
      openSingleUploadDialog(file.name || "Selected image", fileInput);
      if (status) status.textContent = "Uploading and processing…";
      try {
        const result = await uploadItemImages([file], {
          contextId: selectedContextId(),
          signal: controller.signal,
          onProgress: ({ completed, total, filename, status: progressStatus, attempt }) => {
            if (activeSingleUpload !== controller) return;
            if (progressStatus === "rendering") uploadStatus.textContent = `Rendering PDF page ${completed + 1} of ${total}…`;
            else if (progressStatus === "hashing") uploadStatus.textContent = `Preparing ${completed + 1}/${total}: ${filename}`;
            else if (progressStatus === "uploading") uploadStatus.textContent = `Uploading and processing ${completed + 1}/${total}…`;
            else if (progressStatus === "retrying") uploadStatus.textContent = `Upload interrupted; retrying ${filename} (attempt ${attempt + 1})…`;
            else if (progressStatus === "completed") uploadStatus.textContent = `Uploaded ${completed}/${total}. Starting automatic transcription…`;
            else if (progressStatus === "failed") uploadStatus.textContent = `Upload failed for ${filename}.`;
            else uploadStatus.textContent = "Canceling upload…";
          },
        });
        if (disposed || activeSingleUpload !== controller) return;
        const uploaded = result.batch.files.find((entry) => entry.sequence === 1);
        if (!uploaded || uploaded.status !== UploadBatchFileStatus.COMPLETED) {
          throw new Error("selected file did not complete");
        }
        const itemImageId = uint64ToString(uploaded.itemImageId);
        if (!itemImageId || itemImageId === "0") throw new Error("upload completed without an image identifier");
        const jobId = uint64ToString(uploaded.transcriptionJobId);
        if (!jobId || jobId === "0") throw new Error("upload completed without a transcription job identifier");
        const params = new URLSearchParams({ itemImageId });
        if (result.item.id) params.set("itemId", result.item.id);
        params.set("jobId", jobId);
        window.location.href = workspaceAwarePath(`/editor?${params.toString()}`);
      } catch (error) {
        if (activeSingleUpload !== controller) return;
        const cancellationUnconfirmed = error instanceof UploadBatchCancellationError;
        const canceled = controller.signal.aborted && !cancellationUnconfirmed;
        const message = cancellationUnconfirmed
          ? error.message
          : canceled
            ? "Upload canceled."
            : `Upload failed: ${error instanceof Error ? error.message : String(error)}`;
        if (status) status.textContent = message;
        showSingleUploadResult(message);
      } finally {
        if (activeSingleUpload === controller) activeSingleUpload = undefined;
      }
    };
    document.getElementById("library-form-single")?.addEventListener("submit", (event) => {
      event.preventDefault();
      void submitSingleUpload();
    });
    document.getElementById("library-single-file")?.addEventListener("change", () => void submitSingleUpload());
    document.getElementById("library-form-multi")?.addEventListener("submit", async (event) => {
      event.preventDefault();
      const status = document.getElementById("library-multi-status") as HTMLParagraphElement;
      const files = Array.from((document.getElementById("library-multi-files") as HTMLInputElement).files ?? []);
      if (files.length === 0) return;
      activeMultiUpload?.abort();
      const controller = new AbortController();
      activeMultiUpload = controller;
      try {
        await uploadItemImages(files, {
          contextId: selectedContextId(),
          signal: controller.signal,
          onProgress: ({ completed, total, filename, status: progressStatus }) => {
            if (progressStatus === "rendering") status.textContent = `Rendering PDF page ${completed + 1} of ${total}…`;
            else if (progressStatus === "hashing") status.textContent = `Preparing ${completed + 1}/${total}: ${filename}`;
            else if (progressStatus === "uploading") status.textContent = `Uploading and processing ${completed + 1}/${total}: ${filename}`;
            else status.textContent = `Uploaded ${completed}/${total}: ${filename}`;
          },
        });
        await refreshWorkspaceScopedData();
        renderAll();
      } catch (error) {
        status.textContent = error instanceof UploadBatchCancellationError
          ? error.message
          : controller.signal.aborted
            ? "Batch canceled; select the same files to resume."
            : `Error: ${String(error)}`;
      } finally {
        if (activeMultiUpload === controller) activeMultiUpload = undefined;
      }
    });
    document.getElementById("library-multi-cancel")?.addEventListener("click", () => activeMultiUpload?.abort());
    document.getElementById("library-form-manifest")?.addEventListener("submit", async (event) => {
      event.preventDefault();
      const status = document.getElementById("library-manifest-status") as HTMLParagraphElement;
      const manifestUrl = (document.getElementById("library-manifest-url") as HTMLInputElement).value.trim();
      const mode = (document.querySelector('input[name="library-manifest-mode"]:checked') as HTMLInputElement | null)?.value ?? "import";
      if (!manifestUrl) return;
      try {
		const contextId = selectedContextId();
		const result = await importManifest(manifestUrl, contextId);
        if (mode === "reprocess") {
          for (const image of result.item.images ?? []) {
            const itemImageId = uint64ToString(image.id);
            const canonicalPage = await getAnnotationPage(itemImageId);
			await reprocessItemImage(itemImageId, contextId, canonicalPage.revision);
          }
        }
        if (result.firstItemImageId) {
          window.location.href = workspaceAwarePath(`/editor?${new URLSearchParams({ itemImageId: result.firstItemImageId, itemId: result.item.id }).toString()}`);
          return;
        }
        await refreshWorkspaceScopedData();
        renderAll();
      } catch (error) { status.textContent = `Error: ${String(error)}`; }
    });
  }

  function renderContextsPanel() {
    const metrics = state.contexts.map((ctx) => state.contextMetrics.get(ctx.id.toString()));
    const providers = state.modelCatalog?.transcriptionProviders ?? [];
    const selectedProvider = providers.find((provider) => provider.id === "ollama") ?? providers[0];
    const segmentationModels = state.modelCatalog?.segmentationModels ?? [];
    const defaultSegmentationModel = segmentationModels.find((model) => model.isDefault)?.id ?? segmentationModels[0]?.id ?? "kraken";
    const providerOptions = providers.map((provider) => html`<option value="${provider.id}"${provider.id === selectedProvider?.id ? " selected" : ""}>${provider.label || provider.id}</option>`);
    const modelOptions = (selectedProvider?.models ?? []).map((model) => html`<option value="${model.id}"${model.isDefault ? " selected" : ""}>${model.label || model.id}</option>`);
    const segmentationOptions = segmentationModels.map((model) => html`<option value="${model.id}"${model.id === defaultSegmentationModel ? " selected" : ""}>${model.label || model.id}</option>`);
    setHTML(drawer, html`
      <div class="flex items-start justify-between gap-4"><h2 id="shell-panel-heading" class="text-2xl font-semibold">OCR context library</h2><button id="shell-panel-close" class="${buttons}" type="button">Close</button></div>
      ${state.auth?.authenticated ? html`
        <form id="contexts-create-form" class="${card} mt-5 grid gap-3"><input id="contexts-name" aria-label="Context name" class="${input}" placeholder="Name" required /><label class="grid gap-1 text-sm">Transcription provider<select id="contexts-provider" class="${input}">${providerOptions}</select></label><label class="grid gap-1 text-sm">Transcription model<select id="contexts-model" class="${input}">${modelOptions}</select></label><label class="grid gap-1 text-sm">Segmentation model<select id="contexts-segmentation" class="${input}">${segmentationOptions}</select></label><label class="grid gap-1 text-sm">Document type<select id="contexts-document-type" class="${input}">${(state.modelCatalog?.documentTypes ?? [{id: "generic", description: "General layout"}]).map((profile) => html`<option value="${profile.id}">${profile.id}</option>`)}</select><span class="text-xs text-muted-foreground">Controls how segmentation quality is measured and which layout features are requested</span></label><textarea id="contexts-description" aria-label="Context description" class="${input}" placeholder="Description"></textarea><textarea id="contexts-system-prompt" aria-label="System prompt" class="${input}" placeholder="System prompt"></textarea><label id="contexts-temperature-label" class="grid gap-1 text-sm">Temperature<input id="contexts-temperature" class="${input}" type="number" min="0" max="2" step="0.05" placeholder="Provider default" /></label><label><input id="contexts-default" type="checkbox" /> Set as default</label><button class="${primary}" type="submit">Create context</button><p id="contexts-status" aria-live="polite" class="text-sm text-muted-foreground"></p></form>
        <div class="mt-5 grid gap-3">${state.contexts.map((ctx, index) => html`<article class="${card}"><h3 class="font-semibold">${ctx.name}</h3><p class="text-xs text-muted-foreground">Context ID: ${ctx.id}</p><button type="button" data-context-gt-export="${ctx.id}" class="${buttons}">Export ground truth</button><p class="text-sm text-muted-foreground">${ctx.transcriptionProvider} · ${ctx.transcriptionModel || "default"}</p><p class="mt-2 text-xs text-muted-foreground">Runs ${metrics[index]?.totalRuns ?? 0} · Input ${metrics[index]?.inputTokens ?? 0} · Billed output ${metrics[index]?.billedOutputTokens ?? 0} (thoughts ${metrics[index]?.thoughtTokens ?? 0})</p></article>`)}</div>
      ` : html`<a href="${loginHref(state.auth)}" class="${primary} mt-5">Sign in with Google</a>`}
    `);
    drawer.querySelectorAll<HTMLButtonElement>("[data-context-gt-export]").forEach((button) => button.addEventListener("click", () => void downloadGroundTruth(BigInt(button.dataset.contextGtExport ?? "0"))));
    document.getElementById("shell-panel-close")?.addEventListener("click", () => void openPanel(null));
    const providerSelect = document.getElementById("contexts-provider") as HTMLSelectElement | null;
    const modelSelect = document.getElementById("contexts-model") as HTMLSelectElement | null;
    const systemPrompt = document.getElementById("contexts-system-prompt") as HTMLTextAreaElement | null;
    const temperature = document.getElementById("contexts-temperature") as HTMLInputElement | null;
    const temperatureLabel = document.getElementById("contexts-temperature-label") as HTMLLabelElement | null;
    const syncProviderCapabilities = (refreshModels: boolean) => {
      const provider = providers.find((candidate) => candidate.id === providerSelect?.value) ?? selectedProvider;
      // Some DOM implementations do not initialize select.value from a
      // dynamically-rendered selected option until the next layout pass.
      // Make the catalog default explicit so the dependent model selector is
      // deterministic in browsers, tests, and embedded webviews.
      if (providerSelect && provider && providerSelect.value !== provider.id) {
        providerSelect.value = provider.id;
      }
      if (modelSelect && refreshModels) {
        setHTML(modelSelect, html`${(provider?.models ?? []).map((model) => html`<option value="${model.id}"${model.isDefault ? " selected" : ""}>${model.label || model.id}</option>`)}`);
        const defaultModel = provider?.models.find((candidate) => candidate.isDefault) ?? provider?.models[0];
        if (defaultModel) modelSelect.value = defaultModel.id;
      }
      const model = provider?.models.find((candidate) => candidate.id === modelSelect?.value)
        ?? provider?.models.find((candidate) => candidate.isDefault)
        ?? provider?.models[0];
      if (systemPrompt) {
        systemPrompt.disabled = !provider?.supportsSystemPrompt;
        if (systemPrompt.disabled) systemPrompt.value = "";
      }
      if (temperature && temperatureLabel) {
        temperature.disabled = !model?.supportsTemperature;
        temperatureLabel.hidden = temperature.disabled;
        if (temperature.disabled) temperature.value = "";
      }
    };
    providerSelect?.addEventListener("change", () => syncProviderCapabilities(true));
    modelSelect?.addEventListener("change", () => syncProviderCapabilities(false));
    syncProviderCapabilities(true);
    document.getElementById("contexts-create-form")?.addEventListener("submit", async (event) => {
      event.preventDefault();
      const name = (document.getElementById("contexts-name") as HTMLInputElement).value.trim();
      const status = document.getElementById("contexts-status") as HTMLParagraphElement;
      if (!name) { status.textContent = "Name is required."; return; }
      const temperatureValue = (document.getElementById("contexts-temperature") as HTMLInputElement).value;
      await createContext(create(ContextSchema, {
        name,
        description: (document.getElementById("contexts-description") as HTMLTextAreaElement).value.trim(),
        isDefault: (document.getElementById("contexts-default") as HTMLInputElement).checked,
        documentType: (document.getElementById("contexts-document-type") as HTMLSelectElement).value || "generic",
        segmentationModel: (document.getElementById("contexts-segmentation") as HTMLInputElement).value.trim() || "kraken",
        transcriptionProvider: (document.getElementById("contexts-provider") as HTMLInputElement).value.trim() || "ollama",
        transcriptionModel: (document.getElementById("contexts-model") as HTMLInputElement).value.trim(),
        temperature: temperatureValue === "" ? undefined : Number(temperatureValue),
        systemPrompt: (document.getElementById("contexts-system-prompt") as HTMLTextAreaElement).value.trim(),
      }));
      await refreshWorkspaceScopedData();
      await refreshContextMetrics();
      renderAll();
    });
  }

  function renderSettingsPanel() {
    const workspace = currentWorkspace(state);
    const admin = canAdminWorkspace(state);
    const apiKeyCreationBlocked = apiKeyCreatePending || oneTimeAPIKey !== "";
    const secretProviderOptions = (state.modelCatalog?.transcriptionProviders ?? [])
      .filter((provider) => provider.requiresApiKey)
      .map((provider) => html`<option value="${provider.id}">${provider.label || provider.id}</option>`);
    setHTML(drawer, html`
      <div class="flex items-start justify-between gap-4"><h2 id="shell-panel-heading" class="text-2xl font-semibold">Workspace and account settings</h2><button id="shell-panel-close" class="${buttons}" type="button">Close</button></div>
      ${state.auth?.authenticated ? html`
        <section class="${card} mt-5"><div class="flex items-center justify-between gap-3"><p>${state.auth.user?.email}</p><button id="settings-logout" class="${buttons}" type="button">Logout</button></div></section>
        <section class="${card} mt-4"><h3 class="text-xl font-semibold">${workspace?.name || "Workspace"}</h3><form id="settings-rename-workspace" class="mt-3 flex gap-2"><input id="settings-workspace-name" aria-label="Workspace name" class="${input}" value="${workspace?.name || ""}"${admin ? "" : " disabled"} /><button class="${primary}" type="submit"${admin ? "" : " disabled"}>Rename</button></form><form id="settings-create-workspace" class="mt-3 flex gap-2"><input id="settings-new-workspace-name" aria-label="New workspace name" class="${input}" placeholder="Create a new workspace" /><button class="${buttons}" type="submit">Create workspace</button></form><p id="settings-workspace-status" aria-live="polite" class="mt-2 text-sm text-muted-foreground"></p></section>
        <section class="${card} mt-4"><h3 class="text-xl font-semibold">Workspace members</h3><div class="mt-3 grid gap-2">${state.members.map((member) => html`<div class="flex flex-wrap items-center justify-between gap-2 border-t py-2"><span>${member.user?.email || member.user?.name}</span><select aria-label="Role for ${member.user?.email || member.user?.name}" data-member-role="${uint64ToString(member.user?.id ?? 0n)}" class="${input} max-w-[140px]"${admin ? "" : " disabled"}>${["admin", "write", "create", "read"].map((role) => html`<option value="${role}"${member.role === role ? " selected" : ""}>${role}</option>`)}</select><button data-member-save="${uint64ToString(member.user?.id ?? 0n)}" class="${buttons}" type="button"${admin ? "" : " disabled"}>Save</button><button data-member-remove="${uint64ToString(member.user?.id ?? 0n)}" class="${buttons}" type="button"${admin ? "" : " disabled"}>Remove</button></div>`)}</div><form id="settings-add-member" class="mt-3 grid gap-2 sm:grid-cols-[1fr_140px_auto]"><input id="settings-member-email" aria-label="Member email" class="${input}" placeholder="user@example.edu"${admin ? "" : " disabled"} /><select id="settings-member-role" aria-label="New member role" class="${input}"${admin ? "" : " disabled"}><option>read</option><option>create</option><option>write</option><option>admin</option></select><button class="${primary}" type="submit"${admin ? "" : " disabled"}>Add member</button></form><p id="settings-members-status" aria-live="polite" class="mt-2 text-sm text-muted-foreground"></p></section>
        <section class="${card} mt-4"><h3 class="text-xl font-semibold">Provider secrets</h3><p class="mt-2 text-sm text-muted-foreground">Workspace keys power uploads, reprocessing, and queued transcription. Personal keys are limited to interactive editor enrichment.</p><form id="settings-provider-secret-form" class="mt-3 grid gap-2"><select id="settings-provider-secret-provider" aria-label="Provider" class="${input}"${canWriteWorkspace(state) && secretProviderOptions.length > 0 ? "" : " disabled"}>${secretProviderOptions}</select><input id="settings-provider-secret-name" aria-label="Provider key name" class="${input}" placeholder="Name"${canWriteWorkspace(state) ? "" : " disabled"} /><select id="settings-provider-secret-scope" aria-label="Provider key scope" class="${input}"${canWriteWorkspace(state) ? "" : " disabled"}>${admin ? html`<option value="workspace" selected>Workspace (queued processing)</option>` : ""}<option value="user"${admin ? "" : " selected"}>Personal (editor enrichment only)</option></select><input id="settings-provider-secret-api-key" aria-label="Provider API key" type="password" class="${input}" placeholder="API key"${canWriteWorkspace(state) ? "" : " disabled"} /><button class="${primary}" type="submit"${canWriteWorkspace(state) && secretProviderOptions.length > 0 ? "" : " disabled"}>Save provider key</button><p id="settings-provider-secret-status" aria-live="polite" class="text-sm text-muted-foreground"></p></form><div class="mt-3">${renderProviderSecrets(state.providerSecrets)}</div></section>
        <section class="${card} mt-4"><h3 class="text-xl font-semibold">Workspace tokens</h3>${admin ? html`<form id="settings-api-key-form" aria-busy="${apiKeyCreatePending ? "true" : "false"}" class="mt-3 grid gap-2 sm:grid-cols-[1fr_140px_auto]"><input id="settings-api-key-name" aria-label="Workspace token name" class="${input}" placeholder="Token name"${apiKeyCreationBlocked ? " disabled" : ""} /><select id="settings-api-key-role" aria-label="Workspace token role" class="${input}"${apiKeyCreationBlocked ? " disabled" : ""}><option>read</option><option>create</option><option>write</option><option>admin</option></select><button class="${primary}" type="submit"${apiKeyCreationBlocked ? " disabled" : ""}>${apiKeyCreatePending ? "Creating…" : "Create key"}</button></form>` : ""}<p id="settings-api-key-status" aria-live="polite" class="mt-2 text-sm text-muted-foreground">${apiKeyCreateStatus}</p><div class="mt-3">${admin ? renderAPIKeys(state.apiKeys) : ""}</div></section>
      ` : html`<a href="${loginHref(state.auth)}" class="${primary} mt-5">Sign in with Google</a>`}
    `);
    bindSettingsActions();
  }

  function bindSettingsActions() {
    const workspace = currentWorkspace(state);
    const workspaceStatus = document.getElementById("settings-workspace-status") as HTMLParagraphElement | null;
    const membersStatus = document.getElementById("settings-members-status") as HTMLParagraphElement | null;
    const apiKeyStatus = document.getElementById("settings-api-key-status") as HTMLParagraphElement | null;
    const secretStatus = document.getElementById("settings-provider-secret-status") as HTMLParagraphElement | null;
    document.getElementById("shell-panel-close")?.addEventListener("click", () => void openPanel(null));
    document.getElementById("settings-logout")?.addEventListener("click", async () => { await logout(); window.location.href = "/"; });
    document.getElementById("settings-rename-workspace")?.addEventListener("submit", async (event) => {
      event.preventDefault(); if (!workspace) return;
      await updateWorkspace(workspace.id, (document.getElementById("settings-workspace-name") as HTMLInputElement).value.trim());
      await refreshWorkspaces(); renderAll();
    });
    document.getElementById("settings-create-workspace")?.addEventListener("submit", async (event) => {
      event.preventDefault();
      const name = (document.getElementById("settings-new-workspace-name") as HTMLInputElement).value.trim();
      if (!name) return;
      const created = await createWorkspace(name);
      await refreshWorkspaces(); selectCurrentWorkspace(workspaceIdString(created.workspace?.id)); await refreshWorkspaceScopedData(); await refreshSettingsData(); renderAll();
    });
    document.getElementById("settings-add-member")?.addEventListener("submit", async (event) => {
      event.preventDefault(); if (!workspace) return;
      await addWorkspaceMember(workspace.id, (document.getElementById("settings-member-email") as HTMLInputElement).value.trim(), (document.getElementById("settings-member-role") as HTMLSelectElement).value).catch((error) => { if (membersStatus) membersStatus.textContent = `Add failed: ${String(error)}`; });
      await refreshMembers(); renderAll();
    });
    drawer.querySelectorAll<HTMLButtonElement>("[data-member-save]").forEach((button) => button.addEventListener("click", async () => {
      if (!workspace || !button.dataset.memberSave) return;
      await updateWorkspaceMember(workspace.id, button.dataset.memberSave, drawer.querySelector<HTMLSelectElement>(`[data-member-role="${button.dataset.memberSave}"]`)?.value ?? "read");
      await refreshMembers(); renderAll();
    }));
    drawer.querySelectorAll<HTMLButtonElement>("[data-member-remove]").forEach((button) => button.addEventListener("click", async () => {
      if (!workspace || !button.dataset.memberRemove || !window.confirm("Remove this workspace member?")) return;
      await deleteWorkspaceMember(workspace.id, button.dataset.memberRemove); await refreshMembers(); renderAll();
    }));
    document.getElementById("settings-api-key-form")?.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (apiKeyCreatePending || oneTimeAPIKey) return;
      const form = event.currentTarget as HTMLFormElement;
      const returnFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      const createGeneration = ++apiKeyCreateGeneration;
      const createWorkspaceID = state.currentWorkspaceId;
      const createIsCurrent = () => !disposed
        && createGeneration === apiKeyCreateGeneration
        && createWorkspaceID === state.currentWorkspaceId;
      const request = {
        name: (form.querySelector("#settings-api-key-name") as HTMLInputElement).value.trim(),
        role: (form.querySelector("#settings-api-key-role") as HTMLSelectElement).value,
      };
      apiKeyCreatePending = true;
      apiKeyCreateStatus = "Creating workspace token…";
      syncAPIKeyCreationUI();
      let created: Awaited<ReturnType<typeof createAPIKey>>;
      try {
        created = await createAPIKey(request);
      } catch (error) {
        if (!createIsCurrent()) return;
        apiKeyCreatePending = false;
        apiKeyCreateStatus = `Create failed: ${String(error)}`;
        syncAPIKeyCreationUI();
        return;
      }
      if (!createIsCurrent()) {
        await deleteAPIKey(created.apiKey.id, { workspaceId: createWorkspaceID }).catch(() => undefined);
        return;
      }
      openAPIKeyDialog(created.key, returnFocus);
      apiKeyCreatePending = false;
      apiKeyCreateStatus = "";
      syncAPIKeyCreationUI();
      const refreshResult = await refreshSettingsData();
      if (!createIsCurrent() || refreshResult === "stale") return;
      if (refreshResult === "failed") {
        apiKeyCreateStatus = "Workspace token was created, but the workspace token list could not be refreshed.";
      }
      renderAll();
    });
    drawer.querySelectorAll<HTMLButtonElement>("[data-api-key-delete]").forEach((button) => button.addEventListener("click", async () => {
      if (!button.dataset.apiKeyDelete || !window.confirm("Delete this API key?")) return;
      await deleteAPIKey(button.dataset.apiKeyDelete).catch((error) => { if (apiKeyStatus) apiKeyStatus.textContent = `Delete failed: ${String(error)}`; });
      await refreshSettingsData(); renderAll();
    }));
    document.getElementById("settings-provider-secret-form")?.addEventListener("submit", async (event) => {
      event.preventDefault();
      await createProviderSecret({ provider: (document.getElementById("settings-provider-secret-provider") as HTMLSelectElement).value, name: (document.getElementById("settings-provider-secret-name") as HTMLInputElement).value.trim(), apiKey: (document.getElementById("settings-provider-secret-api-key") as HTMLInputElement).value.trim(), scope: (document.getElementById("settings-provider-secret-scope") as HTMLSelectElement).value as "user" | "workspace" }).catch((error) => { if (secretStatus) secretStatus.textContent = `Save failed: ${String(error)}`; });
      await refreshSettingsData(); renderAll();
    });
    drawer.querySelectorAll<HTMLButtonElement>("[data-provider-secret-delete]").forEach((button) => button.addEventListener("click", async () => {
      if (!button.dataset.providerSecretDelete || !window.confirm("Delete this provider secret?")) return;
      await deleteProviderSecret(button.dataset.providerSecretDelete).catch((error) => { if (secretStatus) secretStatus.textContent = `Delete failed: ${String(error)}`; });
      await refreshSettingsData(); renderAll();
    }));
    void workspaceStatus;
  }

  async function openLogsModal(itemId: string) {
    const item = state.items.find((entry) => entry.id === itemId);
    if (!item) return;
    const loadGeneration = ++modalLoadGeneration;
    modalReturnFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    modal.classList.remove("hidden");
    modal.classList.add("flex");
    modal.setAttribute("aria-hidden", "false");
    modalTitle.textContent = `${item.name || item.id} (${item.id})`;
    setHTML(modalBody, html`<p class="text-muted-foreground">Loading logs...</p>`);
    syncDialogInertness();
    (document.getElementById("shell-modal-close") as HTMLButtonElement | null)?.focus({ preventScroll: true });
    const audits = await listItemProviderCallAudits(item.id, 100).catch(() => []);
    if (loadGeneration !== modalLoadGeneration) return;
    setHTML(modalBody, audits.length === 0 ? html`<p class="text-muted-foreground">No provider logs recorded for this item yet.</p>` : html`<div class="grid gap-3">${audits.map((audit) => html`<article class="${card}"><p>${audit.provider} ${audit.model} (${audit.operation})</p><p class="text-xs text-muted-foreground">${formatDateTime(audit.createdAt)} · ${audit.durationMs} ms · Input ${audit.inputTokens} · Billed output ${audit.billedOutputTokens} (thoughts ${audit.thoughtTokens})${audit.httpStatus ? ` · HTTP ${audit.httpStatus}` : ""}</p>${audit.errorMessage ? html`<p class="text-destructive">${audit.errorMessage}</p>` : ""}</article>`)}</div>`);
  }

  async function downloadItemExport(itemId: string, format: AnnotationExportFormat): Promise<void> {
    const currentAction = state.itemExports.get(itemId);
    if (currentAction?.deleting || currentAction?.busyFormat !== undefined) return;
    state.itemExports.set(itemId, { busyFormat: format });
    renderAll();
    try {
      const { item, expectedRevisions } = await getItemExportSnapshot(itemId);
      const prepared = await prepareItemExport(item.id, format, expectedRevisions);
      const downloadURL = new URL(prepared.downloadUrl, window.location.origin);
      if (
        !prepared.downloadUrl.startsWith("/")
        || prepared.downloadUrl.startsWith("//")
        || downloadURL.origin !== window.location.origin
        || !downloadURL.pathname.startsWith("/v1/item-exports/")
        || downloadURL.pathname === "/v1/item-exports/"
      ) {
        throw new Error("export service returned an invalid download URL");
      }
      state.itemExports.delete(itemId);
      window.location.href = workspaceAwarePath(`${downloadURL.pathname}${downloadURL.search}${downloadURL.hash}`);
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      state.itemExports.set(itemId, { error: `Export failed: ${message}` });
    } finally {
      renderAll();
    }
  }

  function bindSharedItemActions() {
    app.querySelectorAll<HTMLButtonElement>("[data-item-gt-export]").forEach((button) => button.addEventListener("click", () => void downloadGroundTruth(0n,button.dataset.itemGtExport ?? "")));
    app.querySelectorAll<HTMLButtonElement>("[data-item-profile]").forEach((button) => button.addEventListener("click", async () => {
      const itemId = button.dataset.itemProfile ?? "";
      const loadGeneration = ++modalLoadGeneration;
      modalReturnFocus = button;
      modal.classList.remove("hidden");
      modal.classList.add("flex");
      modal.setAttribute("aria-hidden", "false");
      modalTitle.textContent = "Document type";
      setHTML(modalBody, html`<p>Loading document type…</p>`);
      syncDialogInertness();
      (document.getElementById("shell-modal-close") as HTMLButtonElement | null)?.focus();
      try {
        const item = await getItem(itemId);
        if (loadGeneration !== modalLoadGeneration) return;
        setHTML(modalBody, html`<label class="grid gap-2">Document type<select id="item-document-type" class="${input}"${canWriteWorkspace(state) ? "" : " disabled"}><option value="">Inherit processing context</option>${(state.modelCatalog?.documentTypes ?? []).map((profile) => html`<option value="${profile.id}">${profile.id}</option>`)}</select></label><p class="mt-2 text-sm text-muted-foreground">Controls how segmentation quality is measured and which layout features are requested. Applies to future processing.</p><p id="item-document-type-status" role="status"></p>`);
        const select = modalBody.querySelector<HTMLSelectElement>("#item-document-type")!;
        select.value = item.documentType;
        select.addEventListener("change", async () => {
          select.disabled = true;
          const status = modalBody.querySelector<HTMLElement>("#item-document-type-status")!;
          try {
            await setItemDocumentType(item.id, select.value);
            item.documentType = select.value;
            status.textContent = "Document type saved.";
          } catch (error) {
            select.value = item.documentType;
            status.textContent = `Save failed: ${String(error)}`;
          } finally { select.disabled = false; }
        });
      } catch (error) {
        if (loadGeneration === modalLoadGeneration) setHTML(modalBody, html`<p role="alert">Could not load document type: ${String(error)}</p>`);
      }
    }));
    app.querySelectorAll<HTMLButtonElement>("[data-item-logs]").forEach((button) => button.addEventListener("click", () => void openLogsModal(button.dataset.itemLogs ?? "")));
    app.querySelectorAll<HTMLButtonElement>("[data-item-export]").forEach((button) => button.addEventListener("click", () => {
      const itemId = button.dataset.itemExport ?? "";
      const exportOption = itemExportFormats.find(({ format }) => `${format}` === button.dataset.itemExportFormat);
      if (itemId && exportOption) void downloadItemExport(itemId, exportOption.format);
    }));
    app.querySelectorAll<HTMLButtonElement>("[data-item-delete]").forEach((button) => button.addEventListener("click", async () => {
      const itemId = button.dataset.itemDelete ?? "";
      const currentAction = state.itemExports.get(itemId);
      if (!itemId || currentAction?.deleting || currentAction?.busyFormat !== undefined) return;
      if (!window.confirm(`Delete item "${itemId}"?`)) return;
      state.itemExports.set(itemId, { ...currentAction, deleting: true, error: undefined });
      renderAll();
      try {
        await deleteItem(itemId);
        state.itemExports.delete(itemId);
        await refreshWorkspaceScopedData();
        if (state.panel) await ensurePanelData(state.panel);
      } catch (error) {
        const message = error instanceof Error ? error.message : String(error);
        state.itemExports.set(itemId, { deleting: false, error: `Delete failed: ${message}` });
      } finally {
        renderAll();
      }
    }));
  }

  async function downloadGroundTruth(contextID: bigint, itemID = ""): Promise<void> {
    try {
      const content = await exportGroundTruth(contextID,itemID);
      const url = URL.createObjectURL(new Blob([new Uint8Array(content)], {type:"application/zip"}));
      const link = document.createElement("a");
      link.href = url;
      link.download = "ground-truth.zip";
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(url),1000);
    } catch (error) {
      state.dataError = `Ground truth export failed: ${String(error)}`;
      renderAll();
    }
  }

  function renderDrawer() {
    if (!state.panel) {
      backdrop.classList.add("hidden");
      drawer.classList.add("translate-x-full");
      drawer.setAttribute("aria-hidden", "true");
      drawer.removeAttribute("aria-labelledby");
      drawer.replaceChildren();
      return;
    }
    backdrop.classList.remove("hidden");
    drawer.classList.remove("translate-x-full");
    drawer.setAttribute("aria-hidden", "false");
    drawer.setAttribute("aria-labelledby", "shell-panel-heading");
    if (state.panel === "contexts") renderContextsPanel();
    else renderSettingsPanel();
  }

  function renderAccountFab() {
    setHTML(accountFab, state.auth?.authenticated ? html`<button id="shell-account-button" class="${buttons}" type="button"><span class="flex size-8 items-center justify-center rounded-full bg-primary text-xs font-semibold text-primary-foreground">${avatar(state.auth)}</span><span>${currentWorkspaceRole(state) || "Settings"}</span></button>` : html`<a href="${loginHref(state.auth)}" class="${buttons}">Sign in</a>`);
    document.getElementById("shell-account-button")?.addEventListener("click", () => void openPanel("settings"));
  }

  function renderAll() {
    renderTopbar();
    renderLibrary();
    renderDrawer();
    renderAccountFab();
    bindSharedItemActions();
    syncDialogInertness();
  }

  function closeLogsModal() {
    modalLoadGeneration++;
    modal.classList.add("hidden");
    modal.classList.remove("flex");
    modal.setAttribute("aria-hidden", "true");
    syncDialogInertness();
    modalReturnFocus?.focus({ preventScroll: true });
    modalReturnFocus = null;
  }

  function trapDialogFocus(event: KeyboardEvent, container: HTMLElement) {
    if (event.key !== "Tab") return;
    const focusable = Array.from(container.querySelectorAll<HTMLElement>(
      'button:not([disabled]), a[href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
    )).filter((element) => !element.hidden && element.getAttribute("aria-hidden") !== "true");
    if (focusable.length === 0) return;
    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  }

  const handleDialogKeyDown = (event: KeyboardEvent) => {
    if (!uploadDialog.classList.contains("hidden")) {
      if (event.key === "Escape") {
        event.preventDefault();
        if (activeSingleUpload) activeSingleUpload.abort();
        else closeSingleUploadDialog();
      } else {
        trapDialogFocus(event, uploadDialog);
      }
      return;
    }
    if (!apiKeyDialog.classList.contains("hidden")) {
      if (event.key === "Escape") {
        event.preventDefault();
        closeAPIKeyDialog();
      } else {
        trapDialogFocus(event, apiKeyDialog);
      }
      return;
    }
    if (!modal.classList.contains("hidden")) {
      if (event.key === "Escape") {
        event.preventDefault();
        closeLogsModal();
      } else {
        trapDialogFocus(event, modal);
      }
      return;
    }
    if (state.panel) {
      if (event.key === "Escape") {
        event.preventDefault();
        void openPanel(null);
      } else {
        trapDialogFocus(event, drawer);
      }
    }
  };

  document.getElementById("shell-modal-close")?.addEventListener("click", closeLogsModal);
  document.getElementById("shell-api-key-copy")?.addEventListener("click", () => void copyOneTimeAPIKey());
  document.getElementById("shell-api-key-done")?.addEventListener("click", () => closeAPIKeyDialog());
  uploadCancel.addEventListener("click", () => {
    if (activeSingleUpload) {
      uploadStatus.textContent = "Canceling upload…";
      activeSingleUpload.abort();
    } else {
      closeSingleUploadDialog();
    }
  });
  modal.addEventListener("click", (event) => { if (event.target === modal) closeLogsModal(); });
  backdrop.addEventListener("click", () => void openPanel(null));
  document.addEventListener("keydown", handleDialogKeyDown);

  await refreshAuth();
  await refreshWorkspaces();
  await refreshWorkspaceScopedData();
  if (state.panel) await ensurePanelData(state.panel);
  renderAll();

  const subscription = state.auth?.authenticated ? subscribeToEvents({ types: ["dev.scribe.transcription.completed", "dev.scribe.transcription.failed", "dev.scribe.annotations.created", "dev.scribe.annotations.published"] }, () => {
    void refreshAfterWorkspaceEvent();
  }) : null;
  const queueTimer = state.auth?.authenticated ? window.setInterval(() => void refreshQueue(), 15000) : undefined;
  window.addEventListener("pagehide", () => {
    disposed = true;
    invalidatePendingAPIKeyCreation();
    modalLoadGeneration++;
    closeAPIKeyDialog({ restoreFocus: false });
    if (itemSearchTimer !== undefined) window.clearTimeout(itemSearchTimer);
    if (queueTimer !== undefined) window.clearInterval(queueTimer);
    itemScrollObserver?.disconnect();
    itemListAbortController?.abort();
    activeSingleUpload?.abort();
    activeMultiUpload?.abort();
    document.removeEventListener("keydown", handleDialogKeyDown);
    subscription?.close();
  }, { once: true });
}
