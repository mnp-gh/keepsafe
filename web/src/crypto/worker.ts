// The Web Worker the browser's encryption runs in (#175).
import { serve, type Port } from "./serve";

serve(self as unknown as Port);
