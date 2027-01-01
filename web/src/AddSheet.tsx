import { useRef, useState } from "react";
import { Icon, Sheet } from "./ui";
import { useNameSelection } from "./useNameSelection";

export function NameForm({ label, initial, action, onSubmit, onCancel }: { label: string; initial: string; action: string; onSubmit: (name: string) => void; onCancel: () => void }) {
  const [name, setName] = useState(initial);
  const input = useRef<HTMLInputElement>(null);
  useNameSelection(input, initial);
  return (
    <form className="name-form" onSubmit={(event) => (event.preventDefault(), onSubmit(name.trim()))}>
      <label htmlFor="name">{label}</label>
      <input id="name" ref={input} value={name} onChange={(event) => setName(event.target.value)} autoFocus autoComplete="off" />
      <div className="sheet-actions">
        <button type="button" className="button" onClick={onCancel}>
          Cancel
        </button>
        <button className="button primary" disabled={!name.trim() || name === initial}>
          {action}
        </button>
      </div>
    </form>
  );
}

/** Upload, Camera and Folder. A File Password is chosen afterwards, on the last step of an upload. */
export function AddSheet({
  title,
  onClose,
  onUpload,
  onCamera,
  onUploadFolder,
  onFolder,
}: {
  title: string;
  onClose: () => void;
  onUpload: () => void;
  onCamera: () => void;
  onUploadFolder?: () => void;
  onFolder: (name: string) => void;
}) {
  const [naming, setNaming] = useState(false);
  return (
    <Sheet title={title} onClose={onClose}>
      {naming ? (
        <NameForm label="Folder name" initial="" action="Make folder" onSubmit={(name) => (onClose(), onFolder(name))} onCancel={onClose} />
      ) : (
        <>
          <div className="add-actions">
            <button className="add-action" onClick={onUpload}>
              <Icon name="upload" size={28} />
              Upload
            </button>
            {onUploadFolder && (
              <button className="add-action" onClick={onUploadFolder}>
                <Icon name="uploadFolder" size={28} />
                Upload folder
              </button>
            )}
            <button className="add-action" onClick={onCamera}>
              <Icon name="camera" size={28} />
              Camera
            </button>
            <button className="add-action" onClick={() => setNaming(true)}>
              <Icon name="newFolder" size={28} />
              Folder
            </button>
          </div>
        </>
      )}
    </Sheet>
  );
}
