use anyhow::{Context, Result};
use flate2::read::GzDecoder;
use std::{
    collections::HashMap,
    fs::File,
    io::Read,
    path::{Path, PathBuf},
};

pub enum Fixture {
    Directory(PathBuf),
    Archive {
        path: PathBuf,
        files: HashMap<PathBuf, Vec<u8>>,
    },
}

impl Fixture {
    pub fn open(path: PathBuf, directory: Option<PathBuf>) -> Result<Self> {
        if let Some(dir) = directory {
            return Ok(Self::Directory(dir));
        }
        let file = File::open(&path).with_context(|| format!("open {}", path.display()))?;
        let mut archive = tar::Archive::new(GzDecoder::new(file));
        let mut files = HashMap::new();
        for entry in archive.entries()? {
            let mut entry = entry?;
            if entry.header().entry_type().is_file() {
                let name = entry.path()?.into_owned();
                let mut bytes = Vec::new();
                entry.read_to_end(&mut bytes)?;
                files.insert(name, bytes);
            }
        }
        Ok(Self::Archive { path, files })
    }

    pub fn read(&self, name: &str) -> Result<Vec<u8>> {
        match self {
            Self::Directory(dir) => {
                let path = dir.join(name);
                std::fs::read(&path).with_context(|| format!("read {}", path.display()))
            }
            Self::Archive { path, files } => files
                .get(Path::new(name))
                .cloned()
                .with_context(|| format!("missing {name} in {}", path.display())),
        }
    }
}
