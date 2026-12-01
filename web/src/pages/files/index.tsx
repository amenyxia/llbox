import { useState } from "react";
import { Download, FolderOpen } from "lucide-react";
import { useCan } from "@/lib/auth";
import { PageHeader } from "@/components/ui/misc";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { AddModelDialog, type AddModelInitial } from "@/pages/models/add-dialog";
import { FileBrowser } from "./browser";
import { Downloader } from "./download";

export function FilesPage() {
  const canManage = useCan("files.manage");
  const [tab, setTab] = useState("files");
  const [path, setPath] = useState(".");
  const [adding, setAdding] = useState<AddModelInitial | null>(null);
  return (
    <div>
      <PageHeader title="Files & downloads" description="Your models folder, and a way to download new models from Hugging Face." />
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList className="mb-4">
          <TabsTrigger value="files">
            <FolderOpen /> Files
          </TabsTrigger>
          <TabsTrigger value="download">
            <Download /> Download
          </TabsTrigger>
        </TabsList>
        <TabsContent value="files">
          <FileBrowser path={path} onPath={setPath} onAddModel={(p) => setAdding({ files: [{ path: p, role: /mmproj/i.test(p) ? "mmproj" : "model" }] })} canManage={canManage} />
        </TabsContent>
        <TabsContent value="download">
          <Downloader
            canManage={canManage}
            onOpenFolder={(p) => {
              setPath(p);
              setTab("files");
            }}
            onAddModel={setAdding}
          />
        </TabsContent>
      </Tabs>
      <AddModelDialog open={!!adding} onOpenChange={(o) => !o && setAdding(null)} initial={adding ?? undefined} />
    </div>
  );
}
