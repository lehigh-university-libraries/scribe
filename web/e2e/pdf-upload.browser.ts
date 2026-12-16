import { expect, test } from "@playwright/test";

test("PDF uploads render ordered, nonempty pages and honor cancellation", async ({ page }) => {
  await page.setContent('<style>@page{margin:0}body{margin:0}</style><div style="break-after:page;background:red;height:100vh">First</div><div style="background:blue;height:100vh">Second</div>');
  const pdf = await page.pdf({ width: "2in", height: "2in", printBackground: true });
  await page.goto("/e2e/harness.html");
  const result = await page.evaluate(async (bytes) => {
    const moduleURL = "/src/api/pdf-pages.ts";
    const { renderPDFPages } = await import(moduleURL);
    const file = new File([new Uint8Array(bytes)], "book.PDF", { type: "application/pdf" });
    const files: File[] = [];
    await renderPDFPages(file, 2, undefined, () => {}, (image: File) => files.push(image));
    const pages = await Promise.all(files.map(async (image) => {
      const bitmap = await createImageBitmap(image);
      const ctx = document.createElement("canvas").getContext("2d")!;
      ctx.drawImage(bitmap, 0, 0, 1, 1);
      const [red, , blue] = ctx.getImageData(0, 0, 1, 1).data;
      bitmap.close();
      return [image.name, image.type, red > blue ? "red" : "blue"];
    }));
    const controller = new AbortController();
    let canceled = false;
    let emitted = 0;
    // Wait for PDF.js to paint the page background before interrupting it.
    const originalFill = CanvasRenderingContext2D.prototype.fillRect;
    CanvasRenderingContext2D.prototype.fillRect = function (x, y, width, height) {
      originalFill.call(this, x, y, width, height);
      if (this.canvas.width === 432 && this.canvas.height === 432) {
        queueMicrotask(() => controller.abort());
      }
    };
    try {
      await renderPDFPages(file, 2, controller.signal, () => {}, () => emitted++);
    } catch (error) {
      canceled = error === controller.signal.reason && error instanceof DOMException && error.name === "AbortError";
    } finally {
      CanvasRenderingContext2D.prototype.fillRect = originalFill;
    }
    return { pages, canceled, emitted };
  }, Array.from(pdf));
  expect(result).toEqual({
    pages: [["book-0001.jpg", "image/jpeg", "red"], ["book-0002.jpg", "image/jpeg", "blue"]],
    canceled: true, emitted: 0,
  });
});
