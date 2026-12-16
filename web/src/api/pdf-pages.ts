import { getDocument, GlobalWorkerOptions } from "pdfjs-dist";
import workerURL from "pdfjs-dist/build/pdf.worker.min.mjs?url";

GlobalWorkerOptions.workerSrc = workerURL;

// Render one page at a time so only encoded pages accumulate in the batch.
export async function renderPDFPages(
  file: File,
  remainingPages: number,
  signal: AbortSignal | undefined,
  onPage: (number: number, total: number) => void,
  addPage: (file: File) => void,
): Promise<void> {
  signal?.throwIfAborted();
  const data = new Uint8Array(await file.arrayBuffer());
  signal?.throwIfAborted();
  const root = new URL(import.meta.env.DEV ? "/node_modules/pdfjs-dist/" : "/pdfjs/", location.origin);
  const loading = getDocument({
    data,
    stopAtErrors: true,
    maxImageSize: 100_000_000,
    useWasm: false,
    wasmUrl: new URL("wasm/", root).href,
    cMapUrl: new URL("cmaps/", root).href,
    standardFontDataUrl: new URL("standard_fonts/", root).href,
  });
  let destruction: Promise<void> | undefined;
  let activeRender: (() => void) | undefined;
  const abort = () => {
    if (activeRender) activeRender();
    else destruction = loading.destroy();
  };
  signal?.addEventListener("abort", abort, { once: true });
  try {
    const pdf = await loading.promise;
    if (pdf.numPages > remainingPages) throw new Error("Too many pages for one upload batch.");
    for (let number = 1; number <= pdf.numPages; number++) {
      signal?.throwIfAborted();
      onPage(number, pdf.numPages);
      signal?.throwIfAborted();
      const page = await pdf.getPage(number);
      const canvas = document.createElement("canvas");
      try {
        const { width, height } = page.getViewport({ scale: 1 });
        // Target 216 dpi, keeping unusually large pages within a 64 MiB RGBA buffer.
        const scale = Math.min(3, 8192 / Math.max(width, height), Math.sqrt(16_000_000 / (width * height)));
        const viewport = page.getViewport({ scale });
        canvas.width = Math.ceil(viewport.width);
        canvas.height = Math.ceil(viewport.height);
        if (!canvas.width || !canvas.height) throw new Error("Invalid PDF page dimensions.");
        const render = page.render({ canvas, viewport, background: "white" });
        activeRender = () => render.cancel();
        try {
          await render.promise;
        } finally {
          activeRender = undefined;
        }
        signal?.throwIfAborted();
        const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, "image/jpeg", 0.95));
        signal?.throwIfAborted();
        if (!blob) throw new Error("Could not encode PDF page.");
        const name = file.name.replace(/\.pdf$/i, "") + "-" + String(number).padStart(4, "0") + ".jpg";
        addPage(new File([blob], name, { type: blob.type }));
      } finally {
        canvas.width = canvas.height = 0;
        page.cleanup();
      }
    }
  } catch (error) {
    // PDF.js reports its own cancellation and worker shutdown errors.
    signal?.throwIfAborted();
    throw error;
  } finally {
    signal?.removeEventListener("abort", abort);
    await (destruction ?? loading.destroy());
  }
}
