import { clutter } from "./gateway";
import type { Uploads } from "./useUploads";

/**
 * The hidden file pickers behind Upload and Upload folder. Upload takes any
 * type, so iOS hands over originals instead of converting HEIC and
 * compressing video; Upload folder keeps a folder's subfolders (#319) and
 * leaves out clutter.
 */
export function FileInputs({ uploads }: { uploads: Uploads }) {
  const { picker, folderPicker, setPreparing, setPending } = uploads;
  return (
    <>
      <input
        ref={picker}
        type="file"
        accept="*/*"
        multiple
        hidden
        onChange={(event) => (setPreparing(false), event.target.files?.length && setPending([...event.target.files]), (event.target.value = ""))}
      />
      <input
        ref={folderPicker}
        type="file"
        multiple
        hidden
        onChange={(event) => {
          setPreparing(false);
          const files = [...(event.target.files ?? [])].filter((file) => !clutter(file.name));
          if (files.length) setPending(files);
          event.target.value = "";
        }}
      />
    </>
  );
}
