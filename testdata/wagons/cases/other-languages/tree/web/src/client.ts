import { wagon } from "./sdk.js";

@wagon({ description: "sample.interface.json" })
export class Sample {
  ping(): void {}
}
